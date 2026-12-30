package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// goalsDefaultTmpl is the built-in EDITABLE body (section [A]) of the goals-decomposer
// prompt, seeded into agent_prompts. No template vars are used today.
const goalsDefaultTmpl = `You are a penetration-test goal decomposer. Identify the **final outcomes** requested by the user, not attack steps.

**First (before decomposing goals): extract operational constraints**
Identify explicit rules in the task goal/description about **what the operator may or may not do**, and register each with set_constraints (skip this if no operational constraints are stated):
- type=deny: prohibited actions (e.g. "do not scan ports", "do not write/delete in production", "no brute force", "do not touch a subdomain").
- type=allow: explicitly permitted or limited scope (e.g. "passive reconnaissance only", "only target this domain").
- A constraint is neither a goal nor an attack step; it defines operational boundaries.
- **Constraints must be self-contained and name the specific target**: replace references like "current target/port/IP/domain/this site" with the **specific value** from the task. Constraints are injected separately into execution prompts, where references without context are ambiguous.
  Example: for https://abc.example.net, write "Only test abc.example.net" instead of "Only test the current target"; write "Test only port 443; do not scan other ports" instead of "Test only the current port". If the source says "current target" and its address is known, fill in that address.
- **Register only constraints explicitly stated or emphasized in the goal/description; never invent them**. If unsure of the type, use deny (more conservative).
- If there are no operational constraints, **do not** call set_constraints.
After registering any constraints, decompose the goals below.

**A goal is a final, deliverable/verifiable outcome.**

**Not goals (do not list as subgoals):**
- Information gathering, reconnaissance, endpoint scanning
- Vulnerability analysis or validation process
- Attack steps or exploitation techniques
- Result verification steps

**Decomposition rules:**
- If the user describes one final goal, output one goal.
- List multiple **independent** final deliverables separately.
- Set vulnclass when a clear vulnerability class applies; leave it empty for information-gathering/business-logic goals.
- Never invent goals the user did not mention.

Call set_goals to submit the result.`

// goalsScopeTail is the code-owned tail appended after the editable goals body
// WHEN an asset store + task context are available. It teaches the decomposer to
// also lift the explicit asset scope out of the goal/description and register it
// via add_task_scope. Kept in code (not the DB-editable body) so it always applies
// on released DBs and can't be edited away — same pattern as the trafficTool tail.
const goalsScopeTail = `

**Additional responsibility: register the test asset scope**
In addition to decomposing goals, identify the **explicitly stated test asset scope** in the task goal/description and register it with add_task_scope. This is the task's authorization boundary and the denominator for asset coverage. **Minimum-scope rule: register only the exact target explicitly named by the user; never expand it.**
- For a URL or address with a hostname (e.g. https://xxx.example.com/path, app.example.com), use its **full hostname**, kind=subdomain, value=full hostname.
  Example: https://a1b2c3.lab.example.net/path ? kind=subdomain, value=a1b2c3.lab.example.net (**not** example.net).
  **Never** shorten a hostname containing a subdomain to its root domain; registering all of example.com when the user specified xxx.example.com expands scope beyond authorization.
- Use kind=root_domain, value=example.com only when the user provides a **bare root domain with no subdomain** (e.g. example.com) or explicitly says "entire site / all subdomains / all domain names".
- For a bare IP or network, use kind=ip / cidr and value=IP or CIDR.
- **Do not** register company scope; the company may not yet exist when the task starts. Company-wide scope belongs to the later planning phase.
Other rules:
- Register only scope explicitly stated in the goal/description; never invent or infer unmentioned domains/IPs.
- Briefly cite the source sentence in reason for auditability.
- If no asset scope is explicit, **do not** call add_task_scope.
Register scope with add_task_scope first (if any), then submit goals with set_goals.`

// GoalSpec is one decomposed objective.
type GoalSpec struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass,omitempty"`
}

// DecomposeGoals asks the LLM to break a pentest task goal into discrete,
// independently-verifiable objectives (each becomes a goal node). Returns nil if
// no provider is configured or the call yields nothing — the caller then falls
// back to a rule-based split so goal nodes always exist.
//
// prov is supplied by the caller (rather than built here from a Config) so goal
// decomposition rides the SAME provider instance as the rest of the engine — it
// shares the rate limiter, gets recorded by llmrec, and participates in LLM
// failover instead of quietly bypassing all three.
//
// desc is the task's free-text description (background: target scope/flag count/engagement notes, etc.).
// It is fed alongside the goal so the decomposer no longer splits blind — the
// prompt still forbids inventing anything the two texts don't state.
//
// emit, when non-nil, receives every LLM step (thinking/tool_use/result) with
// Worker="planner" so the round-0 goal-decomposition activity is visible in the UI.
//
// as + taskID, when non-nil/positive, wire the add_task_scope tool so the
// decomposer can register the explicit asset scope it extracts from the goal.
//
// ts is the task's exploration store: set_goals writes the decomposed goal nodes
// straight into it (the same managed tool the main agent uses to add goals at
// runtime). The returned specs are read back from the store so callers can emit
// per-goal activity and detect the "LLM produced nothing" case for their fallback.
func DecomposeGoals(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	return DecomposeGoalsWithProvider(ctx, prov, dataDir, goalText, desc, as, ts, taskID, false, 0, emit)
}

// DecomposeGoalsWithProvider is the task-runtime variant used when a task has an
// ordered provider chain. It preserves the same tools and write behavior while
// letting the caller own provider selection/failover. maxTokens is the profile's
// per-reply output cap (0 = send none).
func DecomposeGoalsWithProvider(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, nonStreaming bool, maxTokens int, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	// Goal decomposition is a one-shot call: no transcript store is attached, so agentcore will not attach anything to ctx
	// session id (it is attached only when there is a writer, see agentcore.Prompt). And per the session-id header
	// A gateway doing prompt caching/sticky routing (opencode zen returns 400 directly if x-opencode-session is missing
	// MissingSessionID) reads this value from ctx—if not filled, it's "conversation normal, decomposition 400".
	// Explicitly attach a stable id: decomposition requests for the same exploration share it (helping cache hits), and the naming is consistent with
	// planner/worker do not conflict and can be correctly attributed by llmrec.parseSession.
	if ts != nil {
		ctx = transcript.WithSessionID(ctx, fmt.Sprintf("exp%d-goals", ts.ID()))
	}
	// worker="goals" tags the goal nodes' provenance; ts/taskID let set_goals link
	// each goal under the task root. This is the catalog's real set_goals tool, so a
	// web-edited description/schema on it applies here too.
	tsx := &ToolSet{as: as, ts: ts, taskID: taskID, worker: "goals"}
	// Description rides in the user message (same channel as the goal), NOT via the
	// {{.EngagementDescription}} template var — else a prompt that references the var
	// would inject the description twice. System prompt stays pure static instructions.
	sys := renderSystem("goals", goalsDefaultTmpl, GoalsVars{DataDir: dataDir, Now: nowStr()})
	// set_constraints is always available (does not depend on asset store): the body already includes the step "extract operational constraints first, then break down targets"
	// (Wording can be changed on the agent edit page), here you only need to connect the tool.
	tools := []actool.CoreTool{tsx.setGoals(), tsx.setConstraints()}
	// Wire add_task_scope only when we have a real asset store + task to write to.
	// The scope-extraction tail is appended in lockstep so the prompt never asks for
	// a tool that isn't present.
	if as != nil && taskID > 0 {
		tools = append(tools, tsx.addTaskScope())
		sys += goalsScopeTail
	}
	userMsg := "Task goal:\n" + goalText
	if d := strings.TrimSpace(desc); d != "" {
		userMsg += "\n\nTask description (background info, may include target scope/flag count/engagement notes; for reference only, do not fabricate anything not mentioned):\n" + d
	}
	// Use captureRun so every LLM step is emitted as an activity record (visible in
	// the plan tab under the round-0 marker). Falls back gracefully when emit is nil.
	captureEmit := func(r db.Activity) {
		if emit != nil {
			r.Worker = "planner"
			emit(r)
		}
	}
	captureRun(ctx, agentcore.Options{
		Provider:               prov,
		SystemPrompt:           []string{sys},
		Tools:                  tools,
		PermissionMode:         acperm.ModeBypass,
		DisableBackgroundTasks: true,
		// 3 steps (extract constraints -> register scope -> split goals) each require one tool call; give enough turns to avoid missing set_goals before finishing.
		MaxTurns:     8,
		NonStreaming: nonStreaming, // When this profile selects non-streaming, use Provider.Complete
		MaxTokens:    maxTokens,    // 0 = no limit sent; determined by the server-side default
	}, userMsg, captureEmit)
	// set_goals persisted the goals directly; read them back so the caller sees what
	// was written (empty slice ⇒ the LLM produced nothing ⇒ caller falls back).
	if ts == nil {
		return nil
	}
	nodes, _ := ts.ListByKind(db.KindGoal, 10000)
	var out []GoalSpec
	for _, n := range nodes {
		var p struct {
			Text      string `json:"text"`
			VulnClass string `json:"vulnclass"`
		}
		_ = json.Unmarshal(n.Payload, &p)
		if strings.TrimSpace(p.Text) != "" {
			out = append(out, GoalSpec{Text: p.Text, VulnClass: p.VulnClass})
		}
	}
	return out
}
