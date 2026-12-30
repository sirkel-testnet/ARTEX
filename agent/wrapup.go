package agent

import (
	"strings"

	"github.com/Autumn-27/norma/harness"
)

// Wrap-up prompt (wrap-up / settlement prompt): when an agent, due to [step exhaustion (MaxTurns)] or
// [timeout (run_seconds/MaxDuration)] is terminated, the SDK's settlement phase injects this prompt,
// Have the agent first persist content that was identified but not written back, then output a one-sentence summary, to avoid leaving it unfinished.
//
// Each agent's wrap-up prompt can be overridden on demand in the backend (stored in agents.wrapup_prompt); leave it empty to use the one here
// Built-in default. Only the [prompt body] is editable; which tools to disable and how many rounds of budget to give itself at the end are fixed code policies.

// WrapupOverride, if set, returns the stored wrap-up prompt for an agent key and
// whether a non-empty one exists. Wired by the server to the agents table (like
// PromptOverride for system prompts). nil / empty -> the built-in default is used.
var WrapupOverride func(agentKey string) (string, bool)

// WrapupMaxTurnsOverride, if set, returns the admin-configured turn budget for the
// wrap-up phase of an agent and whether a positive one exists. Wired to the agents
// table. nil / ≤0 -> the built-in per-agent default (wrapupTurnDefaults) is used.
var WrapupMaxTurnsOverride func(agentKey string) (int, bool)

// Built-in default wrap-up prompt, indexed by agent key. worker reuses the historically hard-coded settleWrapUpPrompt
// (defined in worker.go), planner/mainagent each have a version; unmatched ones (custom agents) use the generic fallback.
var wrapupDefaults = map[string]string{
	"worker":    settleWrapUpPrompt,
	"planner":   plannerWrapUpDefault,
	"mainagent": mainAgentWrapUpDefault,
}

// wrapupTurnDefaults: built-in default turn budget for each agent's [own] wrap-up phase (can be overridden by a backend value >0).
// Give 10 rounds each to ensure enough steps in the wrap-up phase to persist. If not matched, use genericWrapupTurns.
var wrapupTurnDefaults = map[string]int{
	"worker":    10,
	"planner":   10,
	"mainagent": 10,
}

const genericWrapupTurns = 10

const plannerWrapUpDefault = "Your planning-turn budget is nearly exhausted. Only this round is ending; the system may wake you again as circumstances change, so do not conclude the overall plan. Record the conclusions reached this round, but do not invent intents just to wrap up (zero intents this round is perfectly valid): (1) If you identified directions that should be dispatched now, submit them together with one add_intent call. (2) For goals proven met by a finding/fact, call prove_goal to mark them met. (3) Record any multi-step sequential exploit chain in TodoWrite so you can continue dispatching it next time. End the round when done; no summary is needed."

const mainAgentWrapUpDefault = "Your step budget is nearly exhausted and this interaction is ending. Do not start new exploration or operations. In one standalone plain-text sentence, summarize current progress, key conclusions, and the recommended next step for the user."

const genericWrapUpDefault = "Your budget is exhausted and you are about to be terminated. First write back any completed results not yet recorded, then in one standalone plain-text sentence summarize what you did and the key conclusions (this will be shown as the result of this run)."

// WrapupDefault returns the built-in default wrap-up prompt for an agent key —
// used by the admin UI as the "restore default" value and empty-field placeholder.
func WrapupDefault(agentKey string) string {
	if d, ok := wrapupDefaults[agentKey]; ok {
		return d
	}
	return genericWrapUpDefault
}

// WrapupTurnsDefault returns the built-in wrap-up turn budget for an agent key —
// used by the admin UI as the "0 = default N" hint.
func WrapupTurnsDefault(agentKey string) int {
	if n, ok := wrapupTurnDefaults[agentKey]; ok {
		return n
	}
	return genericWrapupTurns
}

// resolveWrapup returns the effective wrap-up prompt: the DB override (if set and
// non-empty) over the built-in default.
func resolveWrapup(agentKey string) string {
	if WrapupOverride != nil {
		if t, ok := WrapupOverride(agentKey); ok && strings.TrimSpace(t) != "" {
			return t
		}
	}
	return WrapupDefault(agentKey)
}

// resolveWrapupTurns returns the effective wrap-up turn budget: a positive DB
// override over the built-in per-agent default.
func resolveWrapupTurns(agentKey string) int {
	if WrapupMaxTurnsOverride != nil {
		if v, ok := WrapupMaxTurnsOverride(agentKey); ok && v > 0 {
			return v
		}
	}
	return WrapupTurnsDefault(agentKey)
}

// wrapupSettlement builds the settlement config for an agent's run. Prompt and the
// turn budget are admin-editable per agent; disabled tools are code-owned policy so
// a user can't edit away the "stop probing" guardrail. Resolved fresh each run
// (reads DB live), so edits apply on the next run without a restart.
func wrapupSettlement(agentKey string, disabledTools []string) *harness.Settlement {
	return &harness.Settlement{
		Prompt:        resolveWrapup(agentKey),
		DisabledTools: disabledTools,
		MaxTurns:      resolveWrapupTurns(agentKey),
	}
}

// ---------- task-level timeout closing wording (see docs/task-level-timeout-and-closing-design.md)----------
//
// There are [two sets] of closing messages: per-run is "Your budget for this run has been exhausted"; task timeout is
// "The entire task is due and about to end". The semantics are often the opposite (especially planner:per-run says "Don't stop, keep planning",
// Task timeout says "Stop planning at the deadline and make the final decision"). Only configure for worker/planner.

// WrapupTaskTimeoutOverride / ...TurnsOverride: DB overrides for the task-timeout wrap-up prompt and turn count
// (wired to agents.task_timeout_wrapup_prompt / _max_turns, worker/planner only).
var (
	WrapupTaskTimeoutOverride      func(agentKey string) (string, bool)
	WrapupTaskTimeoutTurnsOverride func(agentKey string) (int, bool)
)

var taskTimeoutWrapupDefaults = map[string]string{
	"worker":  workerTaskTimeoutDefault,
	"planner": plannerTaskTimeoutDefault,
}

const workerTaskTimeoutDefault = "The task has reached its overall timeout and is about to end (this is not your run budget; the entire exploration has reached its deadline). This is your last chance: (1) record everything you identified but have not written back?new assets with insert_assets, exploration conclusions/facts with record_fact, and confirmed vulnerabilities with report_finding; (2) do not start any new commands or probes; (3) finish with one standalone plain-text sentence summarizing the key conclusions for your intent."

const plannerTaskTimeoutDefault = "The task has reached its overall timeout and is about to end (the entire task is ending, not just this round). Based on all current facts and findings, make the final goal assessment: call prove_goal to mark every evidence-backed goal as met. Do not generate any new intents (they will not execute at this point). Conclude after the assessment; no summary is needed."

// TaskTimeoutWrapupDefault returns the built-in default task-timeout wrap-up prompt for an agent (for backend placeholder/restore default).
func TaskTimeoutWrapupDefault(agentKey string) string {
	return taskTimeoutWrapupDefaults[agentKey] // Unconfigured (mainagent/chat) returns an empty string
}

// resolveTaskTimeoutWrapup: DB override (non-empty) > built-in default. Empty string means this agent has no task-timeout prompt
// (non-worker/planner); in this case the caller should fall back to the per-run term.
func resolveTaskTimeoutWrapup(agentKey string) string {
	if WrapupTaskTimeoutOverride != nil {
		if t, ok := WrapupTaskTimeoutOverride(agentKey); ok && strings.TrimSpace(t) != "" {
			return t
		}
	}
	return TaskTimeoutWrapupDefault(agentKey)
}

func resolveTaskTimeoutTurns(agentKey string) int {
	if WrapupTaskTimeoutTurnsOverride != nil {
		if v, ok := WrapupTaskTimeoutTurnsOverride(agentKey); ok && v > 0 {
			return v
		}
	}
	return resolveWrapupTurns(agentKey) // Defaults to the per-run turn count
}

// wrapupSettlementForTask builds settlement for a worker/planner run that is aware
// of the task deadline. See §5 of the design doc:
//   - clamped=true  -> this run was clamped by the task deadline: ending due to Timeout = task reached its deadline -> task timeout wording;
//     For MaxTurns termination = steps run out first within the squeeze window, task still has a few minutes left -> fall back to per-run wording.
//   - clamped=false -> the task is still early: both reasons use per-run wording (i.e. degrade to wrapupSettlement).
//
// The PromptByReason given to the harness selects on the fly by the [actual] reason at wrap-up; without build it will mismatch.
func wrapupSettlementForTask(agentKey string, disabledTools []string, clamped bool) *harness.Settlement {
	perRun := resolveWrapup(agentKey)
	st := &harness.Settlement{
		Prompt:        perRun, // Fallback (also the value of both reasons when not clamped)
		DisabledTools: disabledTools,
		MaxTurns:      resolveWrapupTurns(agentKey),
	}
	if clamped {
		if tt := resolveTaskTimeoutWrapup(agentKey); tt != "" {
			st.PromptByReason = map[harness.TerminalReason]string{
				harness.ReasonTimeout:  tt,     // Task due
				harness.ReasonMaxTurns: perRun, // Steps run out first while the task still has time
			}
			st.MaxTurns = resolveTaskTimeoutTurns(agentKey)
		}
	}
	return st
}
