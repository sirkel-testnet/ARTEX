package server

import (
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// Server-side parsing of the retry policy, see docs/LLM-retry-design.md. Among the five layers:
//   - Connection setup / empty response / same-provider safety window are "per-endpoint"; each LLM config can override them
//     Global default (if a field in the profile is left empty, it inherits the global value; if the global value is also unset, the built-in default is used);
//   - Circuit breaker / intent rerun are process-level, with only one global copy.
//
// Global policy reads one DB row of settings once; call sites are all on low-frequency paths (building provider, work finalization,
// saving config), not worth adding another cache layer; circuit-breaker parameters are the exception—they are read on every failure path, so
// Pushed by applyRetryPolicy to Registry for storage.

// retryPolicy reads the global policy; a nil DB yields the zero policy (all
// layers on their built-in defaults).
func (s *Server) retryPolicy() db.LLMRetryPolicy {
	if s.m == nil || s.m.pg == nil {
		return db.LLMRetryPolicy{}
	}
	return s.m.pg.LLMRetryPolicy()
}

// resolveRetry layers one profile's override on top of the global policy and
// converts the result into the form agent.Config carries. Rules combine field by
// field, so a profile that only pins an interval still inherits the global count.
func resolveRetry(o db.RetryOverride, pol db.LLMRetryPolicy) agent.RetryConfig {
	connect := o.Connect.Or(pol.Connect)
	empty := o.Empty.Or(pol.Empty)
	stream := o.Stream.Or(pol.Stream)
	return agent.RetryConfig{
		// The count here keeps the original semantics of “0=default / negative=off”: SDK's MaxRetries /
		// EmptyResponseRetries is completely isomorphic to it; just let it parse itself.
		ConnectAttempts: connect.Attempts, ConnectInterval: connect.Interval(),
		EmptyAttempts: empty.Attempts, EmptyInterval: empty.Interval(),
		StreamAttempts: stream.Attempts, StreamInterval: stream.Interval(),
	}
}

// applyProfileRetry fills cfg.Retry for a profile read from the DB.
func (s *Server) applyProfileRetry(cfg *agent.Config, p *db.LLMProfile) {
	if p == nil {
		return
	}
	cfg.Retry = resolveRetry(p.Retry, s.retryPolicy())
}

// Default for circuit breaker (round-robin cooldown), consistent with llmpool built-in — only overridden here when the user has configured a value.
// See modelErrorRetries / modelErrorRetryBackoff in engine.go for intent rerun defaults.

// applyRetryPolicy pushes the process-wide layers of the policy into the objects
// that consume them on a hot path: the circuit-breaker registry. Called at
// startup and whenever the policy is saved.
func (s *Server) applyRetryPolicy() {
	pol := s.retryPolicy()
	if s.llmHealth != nil {
		s.llmHealth.SetPolicy(pol.Breaker.Attempts, pol.Breaker.Interval())
	}
}

// modelErrorRetryPolicy resolves the intent-level replay knobs (layer ⑤): how
// many times a model_error work is re-run and how long to back off between runs.
func (e *Engine) modelErrorRetryPolicy() (retries int, backoff time.Duration) {
	retries, backoff = modelErrorRetries, modelErrorRetryBackoff
	if e == nil || e.m == nil || e.m.pg == nil {
		return retries, backoff
	}
	rule := e.m.pg.LLMRetryPolicy().Intent
	if rule.Attempts != 0 {
		retries = max(rule.Attempts, 0)
	}
	if d := rule.Interval(); d > 0 {
		backoff = d
	}
	return retries, backoff
}

// emptyTurnNudgeLimit resolves how many empty-turn continuations one work may
// inject (see steerHooks.Stop). It deliberately reuses layer 2's knob — \"empty response
// 'retry count': both are two means to the same end. The SDK layer handles 'not having a single content block'; the method is to
// Resend the same request as-is; this handles "thinking only, with neither content nor tools", by appending an instruction to make
// Model continues with existing thinking (resending as-is is meaningless for this context-shape-determined no-op). Empty-check criteria
// Different because the SDK uses "whether any event was yielded" as the criterion, while thinking deltas are themselves events—but user-configured
// The intent behind "retry empty responses N times" is "try again when the model produces no substantive content"; the two layers share a single count
// to align with this mental model.
//
// Read the global policy rather than a profile's override: a run may switch profile midway due to failover, and this
// is the total quota gate for the whole intent and should not change when switching endpoints. Semantics are isomorphic to the SDK's emptyRetries():
// 0 = default defaultEmptyTurnNudges;-1 (negative) = disable idle continuation;>0 = use that value.
func (e *Engine) emptyTurnNudgeLimit() int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return defaultEmptyTurnNudges
	}
	switch n := e.m.pg.LLMRetryPolicy().Empty.Attempts; {
	case n == 0:
		return defaultEmptyTurnNudges
	case n < 0:
		return 0
	default:
		return n
	}
}
