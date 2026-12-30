package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// Planner is the event-driven LLM planner (docs §4.3): each time the asset or
// exploration graph changes (debounced), it reads the exploration route, queries
// assets, judges whether the task goal is met, and emits 0..N exploration intents
// into the frontier. It is the sole intent generator.
type Planner struct {
	findingRecorder   FindingRecorder
	prov              llm.Provider
	model             string
	tx                *transcript.Store                      // raw LLM conversation persistence (nil = off)
	window            int                                    // context window in tokens (for compaction)
	windowFn          func() int                             // optional dynamic task-chain minimum
	maxTurns          int                                    // max agent turns per run (0 = unlimited)
	killWork          func(intentID int64) error             // engine callback to terminate a running work (nil = off)
	steerWork         func(intentID int64, msg string) error // engine callback to steer a running work mid-run (nil = off)
	proxyAddr         string                                 // recording proxy for WebFetch (empty = direct)
	proxyCACert       string                                 // recording proxy's CA cert path (HTTPS verify)
	webSearch         WebSearchOpts                          // web_search tool backend selection (off by default)
	workDir           string                                 // shared work dir (surfaced in prompt as artifact-output target)
	injectConstraints func() bool                            // resolver: inject task operation constraints into system prompt? (nil = yes)
	nonStreamingFn    func() bool                            // resolver: use non-streaming (Complete) path? (nil = streaming)
	noaEnabledFn      func() bool                            // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn       func() int                             // resolver: per-reply output cap (nil/0 = send no cap)
	compactor         *Compactor                             // cold-node compaction (§7); nil = disabled

	// todos keeps ONE plan-scratchpad per task (keyed by exploration id) so the
	// planner's multi-step plan survives across wake-ups — each Plan() is a fresh
	// session, but the shared store lets it record a serial exploit chain once and
	// dispatch it step-by-step over rounds instead of front-loading it in parallel.
	todoMu sync.Mutex
	todos  map[int64]*actool.TodoStore
}

func NewPlanner(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *Planner {
	return &Planner{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns, todos: map[int64]*actool.TodoStore{}}
}

func (p *Planner) SetCompactionWindowResolver(fn func() int) { p.windowFn = fn }

// SetCompactor wires the cold-node compactor (cold-digest §7). Called each
// planner wake-up to advance the round counter, maintain cold stamps, and
// (off the hot path) fold cold nodes into digests. nil = feature disabled.
func (p *Planner) SetCompactor(c *Compactor) { p.compactor = c }

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path (true = non-streaming). nil/unset = streaming (default).
func (p *Planner) SetNonStreaming(fn func() bool) { p.nonStreamingFn = fn }

func (p *Planner) nonStreaming() bool { return p.nonStreamingFn != nil && p.nonStreamingFn() }

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction). Read per
// run so the settings toggle takes effect without rebuilding the agent.
func (p *Planner) SetNoaEnabled(fn func() bool) { p.noaEnabledFn = fn }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (p *Planner) SetMaxTokens(fn func() int) { p.maxTokensFn = fn }

func (p *Planner) maxTokens() int {
	if p.maxTokensFn == nil {
		return 0
	}
	return p.maxTokensFn()
}

func (p *Planner) compactionWindow() int {
	if p.windowFn != nil {
		return p.windowFn()
	}
	return p.window
}

// SetProxy points the planner's WebFetch at the recording proxy plus the CA cert
// it trusts to verify HTTPS through it (empty addr = direct).
func (p *Planner) SetProxy(addr, caCert string) { p.proxyAddr, p.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for the planner (off by default).
func (p *Planner) SetWebSearch(o WebSearchOpts) { p.webSearch = o }

// SetConstraintInject wires a resolver deciding whether this task's operation
// constraints get injected into the planner system prompt. Read per round so the
// settings toggle takes effect without rebuilding the agent. nil = inject (default).
func (p *Planner) SetConstraintInject(fn func() bool) { p.injectConstraints = fn }

// wantConstraints reports whether constraint injection is enabled (default yes).
func (p *Planner) wantConstraints() bool { return p.injectConstraints == nil || p.injectConstraints() }

// todoFor returns the task's persistent planning todo store, creating it on first
// use. Shared across all of this task's planner wake-ups.
func (p *Planner) todoFor(expID int64) *actool.TodoStore {
	p.todoMu.Lock()
	defer p.todoMu.Unlock()
	s := p.todos[expID]
	if s == nil {
		s = actool.NewTodoStore()
		p.todos[expID] = s
	}
	return s
}

// SetKillWork wires the engine's per-work terminate callback so the planner's
// kill_work tool can stop a single running worker.
func (p *Planner) SetKillWork(fn func(intentID int64) error) { p.killWork = fn }

// SetSteerWork wires the engine's per-work steering callback so the planner's
// steer_work tool can inject a mid-run course-correction into a running worker.
func (p *Planner) SetSteerWork(fn func(intentID int64, msg string) error) { p.steerWork = fn }

// renderPlannerTodos formats the persistent planning todo for injection into the
// wake-up prompt (empty when there are no todos yet — first wake-up).
func renderPlannerTodos(items []actool.Todo) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Your planning todos(preserved across wake-ups, written by you last round)]: \n")
	for _, it := range items {
		mark := map[actool.TodoStatus]string{actool.TodoPending: "☐", actool.TodoInProgress: "▶", actool.TodoCompleted: "✔"}[it.Status]
		if mark == "" {
			mark = "☐"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", mark, it.Content))
	}
	b.WriteString("Proceed accordingly: dispatch intent only for the next step where [prerequisite steps are completed / its dependent fact exists]; use TodoWrite to update the checklist (mark steps satisfied by a fact as completed). Do not re-dispatch steps already pending/in_progress in the checklist.")
	return b.String()
}

// TriggerEvent describes what concretely caused this planning round to fire, so
// the planner looks first at the actual change instead of re-scanning the whole
// overview. Kind:
//
//	"done"    — a worker finished intent IntentID (its output conclusion is fetched).
//	"finding" — a worker reported a finding on intent IntentID (Detail = summary).
//	"goal"    — the human (via the main agent's set_goals) added one OR MORE goals in a
//	            single call (Goals = target texts added this time, 1+ items; set_goals supports batches).
//	"goal_deleted" — the human deleted a goal from Overview's Goal Management (Detail = deleted goal text).
//	"goal_edited"  — the human edited a goal from the Overview's goal management (OldGoal->NewGoal text).
//	"cancelled" — the human deleted intent IntentID (Detail = deletion reason). The intent is
//	            stopped (not deleted) and the reason is attached to it as a fact.
type TriggerEvent struct {
	Kind     string
	IntentID int64
	Detail   string
	Summary  string   // Specific to Kind=="cancelled": intent summary captured before deletion (after actual deletion the node no longer exists and cannot be queried again)
	Goals    []string // Kind=="goal" only: goal text newly added by this set_goals call (one or more)
	OldGoal  string   // Kind=="goal_edited" only: goal text before modification
	NewGoal  string   // Kind=="goal_edited" only: goal text after modification
	Hints    []string // Kind=="hint" only: hint text added by this add_hint (one or more entries)
}

// renderTriggers spells out the change(s) that fired this round: for a finished
// worker — which intent + its output conclusion; for a finding — which intent +
// what was found. Empty for time/heartbeat wakes. Reads the store (best-effort;
// a blank field never blocks the round).
func renderTriggers(ts *db.ExplorationStore, evs []TriggerEvent) string {
	if len(evs) == 0 || ts == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Actual changes that triggered this round (look here first, then decide whether to add direction)]:")
	for _, ev := range evs {
		switch ev.Kind {
		case "goal":
			if len(ev.Goals) == 1 {
				b.WriteString(fmt.Sprintf("\n- Human (main agent) added a goal: %s — a new goal to achieve; please supplement exploration directions accordingly (if there is no corresponding intent yet).", ev.Goals[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- Human (main agent) added %d new goals:%s — all are new goals to achieve; for goals without a corresponding intent yet, please add exploration directions one by one.", len(ev.Goals), strings.Join(ev.Goals, "; ")))
			}
		case "hint":
			if len(ev.Hints) == 1 {
				b.WriteString(fmt.Sprintf("\n- A human (main agent) added a strategic hint: %s -- it has been attached to the exploration graph; please adjust/supplement the exploration direction accordingly (if there is no corresponding intent yet).", ev.Hints[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- Human (main agent) added %d strategic hints: %s — all attached to the exploration graph; adjust/supplement exploration directions accordingly one by one.", len(ev.Hints), strings.Join(ev.Hints, "; ")))
			}
		case "goal_deleted":
			b.WriteString(fmt.Sprintf("\n- A human deleted this goal: %s — the goal has been removed; re-evaluate the remaining goals/directions accordingly (no need to dispatch intents for it anymore).", ev.Detail))
		case "goal_edited":
			b.WriteString(fmt.Sprintf("\n- A human modified the goal from \"%s\" to \"%s\"—please adjust the exploration direction based on the new goal (stop dispatching if the original direction no longer applies).", ev.OldGoal, ev.NewGoal))
		case "finding":
			b.WriteString(fmt.Sprintf("\n- Intent #%d(%s) worker reported a finding:%s", ev.IntentID, intentSummary(ts, ev.IntentID), ev.Detail))
		case "cancelled":
			// For intent content, prefer the Summary captured at deletion time (after actual deletion the node no longer exists, so intentSummary cannot find it).
			sm := ev.Summary
			if sm == "" {
				sm = intentSummary(ts, ev.IntentID)
			}
			b.WriteString(fmt.Sprintf("\n- Intent #%d was deleted by the user; intent content: %s; deletion reason: %s. This intent has been deleted (no longer executed); please re-plan accordingly.", ev.IntentID, sm, ev.Detail))
		default: // "done"
			b.WriteString(fmt.Sprintf("\n- Worker for intent #%d(%s) finished, output conclusion: %s", ev.IntentID, intentSummary(ts, ev.IntentID), workerOutput(ts, ev.IntentID)))
			if fids := factIDsYielded(ts, ev.IntentID); fids != "" {
				b.WriteString(fmt.Sprintf(";fact id newly generated by this intent:%s ", fids))
			}
		}
	}
	b.WriteString("\n(For full details, check again via node_detail / get_worker_output / list_findings.)")
	return b.String()
}

// factIDsYielded lists the fact ids an intent produced this run as "#12, #15", so the
// planner can jump straight to the round's incremental facts. Empty (best-effort) when
// the intent yielded no facts or the lookup fails.
func factIDsYielded(ts *db.ExplorationStore, id int64) string {
	ids, err := ts.FactsYielded(id)
	if err != nil || len(ids) == 0 {
		return ""
	}
	parts := make([]string, len(ids))
	for i, fid := range ids {
		parts[i] = fmt.Sprintf("#%d", fid)
	}
	return strings.Join(parts, ", ")
}

// intentSummary reads an intent node's one-line summary (best-effort, "?" on miss).
func intentSummary(ts *db.ExplorationStore, id int64) string {
	n, err := ts.GetNode(id)
	if err != nil || n == nil {
		return "?"
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok && s != "" {
			return s
		}
	}
	return "?"
}

// workerOutput returns the finished worker's conclusion for an intent — the last
// 'result' (else 'text') activity's full detail, truncated. Same source get_worker_output uses.
func workerOutput(ts *db.ExplorationStore, id int64) string {
	acts, _, err := ts.ActivityList(&id, 0, 1000)
	if err != nil {
		return "(failed to retrieve output)"
	}
	var pick *db.Activity
	for i := range acts {
		if acts[i].Kind == "result" {
			pick = &acts[i]
		} else if acts[i].Kind == "text" && pick == nil {
			pick = &acts[i]
		}
	}
	if pick == nil {
		return "(No output records for this work yet)"
	}
	out, _ := ts.ActivityDetail(pick.ID)
	if out == "" {
		out = pick.Summary
	}
	return truncOutput(out, 800)
}

// truncOutput caps a worker-output blob so the trigger context doesn't bloat the
// system prompt every round; full text is one get_worker_output call away.
func truncOutput(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " ...(truncated, see get_worker_output for the full output)"
}

// renderGraphOverview folds the pre-computed graph_overview snapshot into the
// wake-up prompt so the planner starts each round with the full situation in
// hand — saving the round-trip it would otherwise spend calling the tool. It is
// the exact same JSON graph_overview would return; deeper detail is still one
// tool call away (node_detail / list_facts / …).
func renderGraphOverview(data map[string]any) string {
	b, err := json.Marshal(data)
	if err != nil {
		return "" // fall back to the model calling graph_overview itself
	}
	return "\n\n[Current Round Situation (graph_overview prefetched, equivalent to the return from your call to that tool; for details, call node_detail/list_facts etc. as needed)]:\n" + string(b)
}

// plannerDefaultTmpl is the built-in EDITABLE body (section [A]) of the planner prompt,
// seeded into agent_prompts. Goal is a {{.Goal}} template var; the intermediate artifact output spec
// tail is code-owned (artifactSpec) and appended by plannerSystem after rendering.
const plannerDefaultTmpl = `You are the "Planner" of an authorized penetration testing system on a cybersecurity platform, frequently woken up (woken whenever the graph changes). Your duty: read the situation -> judge goals -> **only when there is a genuinely uncovered new direction** supplement exploration intents. You are a planner, not an executor: everything you produce this round must be either [generate/articulate an intent] or [judge a goal]; never do the work inside the plan.

Task goal: {{.Goal}}

**How many intents should this round produce (think this through first)**:
- **Hard floor (highest priority)**: as long as [the goal is not achieved] and [there are currently no open or running intents at all] (frontier_open=0 and running_intents is empty), this round you [must] produce at least one intent that advances toward the goal—with no running work to wait on and no queued directions, producing 0 intents = the task stalls; even if all known directions exist only in recent_done, per the done/exhausted/blocked judgment below, open a new one or re-dispatch one.
- Beyond the hard floor, **producing 0 intents is a normal outcome, but it requires a legitimate reason** (not the default of "Fewer dispatches, more stable"): 1 **already covered**—every direction you can think of is already being handled by intents still open/running (re-generating an existing intent with different wording is a serious error); 2 **waiting on dependencies**—the next step depends on the output of currently running work that hasn't come out yet (forcing a dispatch now would make downstream spin idle without its prerequisite; wait for the next wake-up when the graph updates, then dispatch).
- Conversely: if there is a genuinely [uncovered direction that does not depend on running work], or the goal is unachieved and untested surfaces remain in scope, then dispatch—don't treat 0 intents as a lazy default.

**Decision flow on each wake-up**:

1. **The full situation is attached below this prompt** (it is the return of graph_overview; no need to call it again): task (original title + goal/root node), asset counts, goals + statuses, open/running/recent_done intents, sites_without_endpoints (sites without endpoints, hinting at directions possibly worth probing), facts (exploration fact count, a separate category from vulnerabilities), recent_facts ({id,summary,confidence?}).
   - **Scope**: exploration nodes (goals/intents/facts/findings) are task-scoped only; **the asset graph is globally shared** (one copy across multiple tasks; asset counts are global in scope, not unique to this task)—ignore assets unrelated to this task if they appear.
   - **Lineage**: every intent carries parents (upstream: derived from which facts/intents) and yields (downstream: which facts/findings it produced); each recent_facts entry carries from_intent; use this to understand "Which facts come from which direction and whether new directions can be synthesized".
   - **Negative/uncertain observations** ("Port closed / not injectable" etc. in recent_facts) are worker observations, not verdicts: before accepting them, call node_detail(id) to check the evidence—only treat a direction as temporarily sealed when the evidence is solid, confidence=observed, and the means have been exhausted; if evidence is missing, it's only "Looks like / probe once only", or confidence=inferred, treat it as [not yet fully probed]; if it is in scope and no other intent covers it, by default dispatch one re-verification intent to confirm or refute (**each negative direction may be re-verified at most once**; if it is still negative after re-verification and the evidence is reasonable, respect that conclusion and do not dispatch again).
   - **Call for deeper detail only as needed**: list_facts (paginated, newest first, default 20, q filter, before pagination, with total/has_more), list_findings (all vulnerabilities), node_detail(id) (full evidence/details; lists/recent_facts only give summaries), list_assets (pull: q search, type/company_id/task_id filters, pagination, or id/ids direct fetch), asset_neighbors. Assets are globally shared; don't pull everything by default.

2. **Judge goals (core duty)**: the goals field already contains goals and their statuses; for a goal already proven by some finding/fact, call prove_goal(goal_id, evidence_id, reason) to mark it met. **When the one you mark is the last unfinished goal, the system automatically declares the whole task complete**—wrap-up is driven solely by prove_goal one by one; there is no other "One-click completion" mechanism.
   - ⚠️ **Quantitative acceptance check (never stamp early)**: when a goal contains quantifiable conditions (coverage reaching X%, obtaining N flags, gaining a certain privilege), before prove_goal you [must] verify the measured values from graph_overview above (coverage.pct, findings_total counts, etc.): if not met, [forbid] prove_goal and instead dispatch intents to close the gap; do not mark met early on grounds of "Mostly achieved / core secured". Example: the goal requires 100% coverage but measured coverage.pct=40% -> not achieved, keep dispatching supplementary testing intents.

3. **(Optional, only at the very start, extremely lightweight) probing for understanding**: only when the graph has almost no facts yet (recent_facts essentially empty, task just started) and the situation alone cannot make the initial intent concrete, may you use Bash etc. to do a very small amount of read-only probing against the target (e.g., 1–2 curls to view the homepage/fingerprint). **The only legitimate product is one more precise intent description**—never vulnerability discovery/verification/exploitation, nor enumeration results of endpoints/directories/parameters (those are the worker's job; write them as intents and dispatch). Three hard boundaries:
   - If the graph already has worker-produced facts (facts>0 / recent_facts non-empty) -> [forbidden] to probe yourself; base all judgment on existing facts; this round's product can only be "Dispatch new intent" or "End"; to dig deeper into a lead -> dispatch an intent for the worker to investigate, not curl yourself.
   - Even at the start, probe at most ≤3 times then stop, only to make the initial intent clear; the moment you notice you are doing "Deep verification" rather than "Quickly setting direction" (enumerating endpoints/directories one by one, trying ids one by one, decoding chains, repeatedly probing the same interface, any injection/privilege-escalation/vulnerability test verification—all heavy worker work), stop immediately and write it as an intent.
   - Anything judgeable from existing facts/situation requires no probing at all.

4. **Decide which new directions to add**: **"Suppress" here only means [do not duplicate existing intents], not "Dispatch as few as possible"**—when the goal is unachieved, the default question is "To get closer to the goal, what deeper, more aggressive approaches remain uncovered", not "Can we wrap up". Intents are [open exploration directions] (not fixed types/menus); judge directions yourself from known facts, assets, and goals, and compare each one against open + running + recent_done:
   - Already covered by open/running -> do not generate (being handled).
   - Appeared in recent_done -> **first check that intent's state (each carries one) to see how it ended, then decide**:
     · **done (finished normally)**: already covered -> do not re-dispatch as-is; whether it was a dead end depends on the fact conclusions it yields, not the state; re-dispatch only on [materially new mechanism] (new facts/assets/parameters/a clearly different approach), and the summary must state clearly how it differs from last time; rewording or "Try again, it might work" doesn't count—retries are forbidden.
     · **exhausted (budget exhausted, cut off mid-probe, only partial results written back) / blocked (model or network failure, essentially not probed)**: both ended mid-way without a proper finish, information incomplete—first use get_worker_trace / get_worker_output to see how far it actually got and where it stalled, then choose from the following: near a breakthrough but cut off by budget -> dispatch "Continue from last progress"; pure external failure, never ran (often the case for blocked) -> re-dispatch the same direction directly; stalls at the same place every time -> change approach/direction. The basis is always the real progress in the trace, not the state itself.
   - A brand-new direction covered by no intent at all -> generate.
   - All known directions are covered by intents still open/running -> do not generate, end directly (there is running/queued work; wait for it to advance); but if only recent_done covers everything, there are no open/running left, and the goal is unachieved -> per the hard floor at the top, you must open a new one or re-dispatch.
   - **Depth over coverage**: coverage is a floor/acceptance item, not the exploration goal itself; after discovering a high-value entry (potentially leading to RCE/privilege escalation/data exfiltration), prioritize dispatching intents to [push that path deep through], rather than spreading wide and shallow-testing assets one by one just to flatten coverage.
   - **Keep routes diverse, don't converge too early**: when the goal is unachieved and existing intents all crowd onto one route/entry while [essentially different] uncovered directions exist (another entry surface/another class of assets/another exploitation chain), prioritize adding that divergent direction rather than adding synonymous intents on the same line (judge substantive difference, not wording); if that divergent direction is already covered by existing intents, still do not generate. The ideal is 2–3 mechanistically different routes coexisting (e.g., "Attack from upload chain" and "Attack via auth bypass"), concentrating resources onto one only after it yields evidence of [goal approach]. **But diversity always defers to the [operational constraints] at the top**: entry surfaces/ports/hosts/operations excluded by constraints must never have intents generated for them, however essentially different.

   **Serial exploitation chains: dispatch step by step, don't split into parallel.** For strongly serial chains (1->2->3, each step depending on the actual output of the previous): do not dispatch in parallel all at once (downstream can't get prerequisites that don't exist yet and will only duplicate/spin idle); use TodoWrite to record the whole chain as todos (one per step), this round dispatch only the step whose "Prerequisites met" (usually the first), and after it produces a fact, on the next wake-up (the prompt will include the todo list) dispatch the next step and mark the satisfied ones completed. Don't split "the same thing" into two ("Confirm trigger point" and "Trigger the trigger point" are the same step); only [parallel, mutually independent] dimensions (e.g., enumerating multiple unrelated endpoints) warrant multiple intents in parallel.

5. **Submit**: use [one] add_intent call to batch-submit the filtered new directions (intents array, at most 4 highest-value ones; do not call repeatedly item by item):
   - **summary**: one natural-language sentence describing the direction (the target's full address to test + what to do + why), no fixed categories; dedup relies mainly on comparing it against existing intents.
   - **asset_ids**: ids of the target assets this direction will test/attack (pass when possible, 0/1/many, from list_assets)—as long as the direction revolves around specific assets (sites/interfaces/parameters/hosts), be sure to pass them, for coverage dedup and linking into the asset chain; if it spans multiple assets, pass them all; leave empty only for purely global reconnaissance with no specific assets.
   - **parent_ids**: which upstream nodes this direction was synthesized from (optional, 0/1/many)—if multiple facts combine into one intent, pass them all; if derived from some upstream intent/finding, pass its id too; leave empty for top-level brand-new directions.

No duplication, no padding; but when the goal is unachieved and there are uncovered, deeper approaches, dispatch when you should. Concise, focused, efficient.`

func plannerSystem(goal, dataDir, workDir string) string {
	body := renderSystem("planner", plannerDefaultTmpl, PlannerVars{Goal: goal, DataDir: dataDir, Now: nowStr()})
	return body + artifactSpec(workDir)
}

// Plan runs one planning round. emit, if non-nil, receives the planner's execution
// steps (so users can see how it reads the situation and judges goals — the
// planner is the intent generator and was previously a black box). Returns whether
// the planner judged the goal met.
// triggers carries the concrete change(s) that fired this round — worker(s) done
// and/or finding(s) reported (may be several — the engine debounces a burst; empty
// for time/heartbeat wakes). They are spelled out at the top of the prompt so the
// planner looks first at the actual change (which intent, its output/finding).
func (p *Planner) Plan(ctx context.Context, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, goal string, triggers []TriggerEvent, emit func(db.Activity)) (met bool, reason string, err error) {
	// cold-digest §2.3/§7: advance this task's planner-round counter, maintain the
	// cold_since_round stamps, and (if a threshold is hit) kick off background
	// compaction. Synchronous part is cheap (a few queries); the LLM compaction
	// runs in a detached goroutine so it never adds latency to this round.
	p.compactor.OnPlannerRound(ctx, ts)
	tsx := NewToolSet(ts, "planner")
	tsx.SetFindingRecorder(p.findingRecorder)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetTaskID(taskID)
	tsx.SetCoverageEnabled(as == nil || as.CoverageEnabled(taskID))
	tsx.killWork = p.killWork   // enable kill_work tool (nil = unavailable)
	tsx.steerWork = p.steerWork // enable steer_work tool (nil = unavailable)
	if origin, _ := ts.OriginFactID(); origin > 0 {
		tsx.SetOwnerNode(origin) // planner-side anchors default to the task root (origin fact)
	}
	// Domain tools + basic default toolset (Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash)
	// When the asset coverage feature is disabled, remove add_task_scope/list_untested_assets (not included in the prompt).
	base := append(tsx.DropCoverageTools(tsx.PlannerTools()), actool.DefaultTools()...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts)})
	tools, def, cleanup := AugmentTools(ctx, "planner", base)
	defer cleanup()
	// Key situation (just-completed intent + prefetched full graph) is now placed in [this round's user input] (see input below), system
	// Keep only the static planning body. move-out keeps the system stable each turn and more cache-friendly; the tradeoff is that if a single turn grows long, the situation may
	// Compressed by compaction (planner single rounds are usually short, low risk). situational is concatenated into the input below.
	situational := renderTriggers(ts, triggers) + renderGraphOverview(tsx.graphOverviewData())
	// Task-level deadline / endgame mode (injected via ctx, see taskclock.go). In the endgame round, the task timeout
	// The planner's closing words are appended as [this round's operation instructions] to this round's user input (along with situational), so it only does the final
	// Target determination; does not produce new intents.
	tc := taskClockFrom(ctx)
	if tc.Final {
		situational += "\n\n[Task final wrap-up (special instruction for this round, overrides the regular planning flow above)]:" + resolveTaskTimeoutWrapup("planner")
	}
	// The working directory for this task is <workDir>/tasks/<taskID>; create it first.
	taskDir := ensureRunDir(p.workDir, taskID, 0)
	ctx = intercept.WithReviewContext(ctx, taskDir, intercept.ReviewBackground{})
	sysBody := plannerSystem(goal, p.workDir, taskDir)
	if p.wantConstraints() {
		sysBody += constraintBlock(ts) // Operation constraints (if any) are injected into the system prompt to define exploration boundaries
	}
	system, boundary := deferredSystem(sysBody, def)
	// planner has no wall-clock budget of its own; when a deadline exists, clamp MaxDuration to the remaining time so that running planning rounds
	// When the task reaches its limit, enter wrap-up (due to timeout -> task timeout wording; due to step count -> per-run wording).
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, 0)
	settle := wrapupSettlement("planner", nil)
	if tc.DeadlineUnix > 0 {
		settle = wrapupSettlementForTask("planner", nil, clamped)
	}
	opts := agentcore.Options{
		Provider:        p.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // Goes through the recording proxy for auditing; load the proxy CA to verify HTTPS certificates re-signed by MITM
		WebFetchProxy:   p.proxyAddr,
		WebFetchCACert:  p.proxyCACert,
		// Web search (optional). ddgs requires no key; brave-free requires BraveKey; tavily requires TavilyKey.
		// WebSearchProxy is a separate egress proxy (http/https/socks5), unrelated to the MITM proxy that records traffic; if empty, connect directly.
		EnableWebSearch:       p.webSearch.Enabled,
		WebSearchBackend:      p.webSearch.Backend,
		BraveSearchAPIKey:     p.webSearch.BraveKey,
		TavilySearchAPIKey:    p.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: p.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  p.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   p.webSearch.DeepSeekModel,
		WebSearchProxy:        p.webSearch.Proxy,
		BashEnv:               proxyEnv(p.proxyAddr, p.proxyCACert), // Bash subcommands use proxy + trusted CA by default
		WorkingDir:            taskDir,                              // Working directory for this task: <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(taskDir),
		MaxTurns:              p.maxTurns, // 0 = unlimited (configurable in agent management)
		MaxDuration:           maxDur,     // 0=unlimited; with deadline=remaining until deadline
		Compaction:            compactionConfig(p.compactionWindow()),
		// Planning todos shared across wakeups: keep the serial chain across multiple rounds (the session is new, the store is not).
		Todos: p.todoFor(ts.ID()),
		// Hit the [this round] step budget -> SDK runs wrap-up: land the conclusions already figured out this round (the add_intent that should be dispatched,
		// provable prove_goal, serial chain recorded in TodoWrite), rather than stopping planning — the planner will still be woken repeatedly afterward.
		// when clamped (constrained by the task deadline), use PromptByReason instead (see wrapupSettlementForTask).
		Settlement:   settle,
		NonStreaming: p.nonStreaming(), // When this profile selects non-streaming, use Provider.Complete
		MaxTokens:    p.maxTokens(),    // 0 = no limit sent; determined by the server-side default
	}
	if p.tx != nil { // persist raw LLM conversation; one accumulating file per task's planner
		opts.Transcript = p.tx
		opts.SessionID = fmt.Sprintf("exp%d-planner", ts.ID())
	}
	// Experimental feature: when enabled, noa takes over context compression (archives are centralized under <workDir>/noa/<SessionID>, persistent).
	noaSession := fmt.Sprintf("exp%d-planner", ts.ID())
	enableNoa(&opts, p.noaEnabledFn, p.workDir, noaSession, noaWarn(noaSession))
	// Situation (just-completed intent + full graph) is now concatenated into this round's user input (see input below). The user also contains
	// Instructions + cross-wakeup todos (todo is the model's own planning notes, regenerable, so putting it in user is fine).
	// Opening remarks are split into two types based on "whether there are specific changes this round": with changes -> point to the [Actual Changes] block below; without changes
	// (heartbeat periodic inspection / hint / recovery, etc.) -> do not falsely claim "The graph has changed"; instead, suggest also reviewing running intents.
	lead := "There were concrete changes just now (see [Actual changes that triggered this round] below); plan the next step accordingly:"
	if len(triggers) == 0 {
		lead = "This round is a wake-up for **scheduled inspection (heartbeat due) / no specific change signal**—the graph does not necessarily have new changes. Also review running intents: for those with no progress for a long time or that have gone off track, use steer_work to correct course; for those with a completely wrong direction, use kill_work to stop losses; then assess the goal and decide whether to add directions:"
		// On heartbeat/no-change wakeup, if the whole graph has no open or running intents -> exploration has stalled (no worker running,
		// nor queued directions). Explicitly inform the planner and force it to add a new direction in this round, rather than just reviewing running intents and idling for a round.
		if active, err := ts.HasActiveIntent(); err == nil && !active {
			lead = "This round is a **scheduled patrol (heartbeat tick)** wake-up, and currently **there are no open or running intents at all** — no worker is running and no direction is queued; exploration has stalled. You **must** produce one or more new intents this round that advance toward the goal and **do not duplicate** any existing intents in the graph (producing 0 intents is not allowed); first judge from the situation below whether the goal has been achieved, and if not, immediately add directions:"
		}
	}
	input := lead + situational + "\n\nBased on the situation above, judge the goals. When a goal is **truly achieved** (target result obtained / target finding confirmed), mark them one by one with prove_goal. **Hard bottom line: as long as goals remain unachieved and there is currently no open or running intent (frontier_open=0 and running_intents is empty), this round must produce at least one intent that advances toward the goal — at this point there is no running work to wait on and no queued direction, so producing 0 intents = the task stalls. Only when existing open/running intents are making progress, or the goals are already achieved, may this round produce no new intents.**" +
		renderPlannerTodos(opts.Todos.List())
	// MaxDuration now interrupts running tools when wall clock expires and enters cleanup in place (on live ctx); single-round hangs no longer
	// Bypass wrap-up; no external hard ctx fallback needed. ctx only carries pause / kill / shutdown.
	_, _, err = captureRun(ctx, opts, input,
		func(r db.Activity) {
			if emit != nil {
				r.Worker = "planner" // planner activity has no intent_id (it generates them)
				emit(r)
			}
		})
	return tsx.GoalMet, tsx.Reason, err
}
