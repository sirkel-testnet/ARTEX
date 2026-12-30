package agent

import (
	"context"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

// This file turns "built-in tools" from pure code into an enumerable, DB-overridable catalog:
//   - BuiltinToolSeeds(): expands the built-in tool sets of the three execution agents into seed records (key +
//     description + parameter schema + default-bound agent), for the server to idempotently seed into the tools table at startup.
//   - ToolResolve hook: at runtime, based on the tools rows in the DB, for assembled tools performs "filter by agent +
//     overrides description/schema + injects parameter defaults". key/handler remain in the code layer; the DB only changes "prose and defaults".
// handler (Call behavior) always comes from code — the DB cannot change it; only the description and default input parameters seen by the model can be changed.

// ToolSeed is a seedable snapshot of a built-in tool: key is CoreTool.Name() (hard-bound to the handler,
// UI read-only), Desc/Schema come from the tool definitions in code, and Agents indicates which agents the code assigns it to by default.
type ToolSeed struct {
	Key    string         // = CoreTool.Name(), primary key, immutable
	Desc   string         // Top-level description (can be overridden in UI)
	Schema map[string]any // Parameter JSON-Schema (structure is read-only; description/default can be changed in the UI)
	Agents []string       // Default bound agent key (worker/planner/mainagent)
}

// builtinToolsByAgent uses a "read-only shell" ToolSet(nil stores) to construct each execution agent's
// Domain toolset. Tool constructors only put closures into Spec and don't dereference store during construction, so nil-safe—
// These tools are only used here to read Name()/Description()/InputSchema(), never Call.
//
// Deliberately [excludes] SDK common tools actool.DefaultTools()(Read/Write/Edit/MultiEdit/LS/Glob/
// Grep/Bash): every agent always has them, with no trade-off of "who to bind to", and most descriptions are in Prompt()
// in (this table only covers Description(), causing misleading partial coverage). No seed -> no DB row -> ToolResolve
// Pass through as-is without overriding; behavior is the same as before. Only artex's own domain tools are entered into the table and manageable.
func builtinToolsByAgent() map[string][]actool.CoreTool {
	ts := NewToolSet(nil, "")
	return map[string][]actool.CoreTool{
		"mainagent": ts.MainAgentTools(),
		"planner":   ts.PlannerTools(),
		"worker":    ts.WorkerTools(),
		// goals (goal decomposer) is bound to set_goals + set_constraints by default: they are used to take the decomposed goals,
		// Extracted operation constraints are written to the library. Shares the same managed tool with mainagent; the web UI can edit description/schema and select per agent.
		"goals": {ts.setGoals(), ts.setConstraints()},
		// auto binds vulnerability reporting + asset management tools by default; other domain tools can be checked as needed in the UI.
		// New databases are written by this seed; old databases are migrated by seedAutoDefaultBindings.
		"auto": {ts.addFinding(), ts.insertAssets(), ts.addCompanyScope(), ts.listAssets(), ts.listCompanies()},
		// pentest (standalone pentest agent) default binding: query assets / insert assets / report vulnerabilities / query vulnerabilities / query enterprises.
		// New databases are written by this seed; old databases are migrated by seedPentestDefaultBindings.
		"pentest": {ts.listAssets(), ts.insertAssets(), ts.addFinding(), ts.listFindings(), ts.listCompanies()},
	}
}

// defaultUnbound: these system tools still enter the catalog as usual (visible on the web side, can be manually checked per agent), but
// By default [not bound to any agent] — ToolResolve discards tools with empty bindings for all agents, so explicit opt-in is required.
// The reason it remains in an agent's base toolset (e.g., goal_met in PlannerTools): one is to let seed be able to
// construct it to get desc/schema; second, after the user manually binds it back, it is in the runtime base, so only then can ToolResolve retain it.
//
// goal_met: bypasses per-goal prove_goal and directly declares [entire task complete] globally; high weight and risk of misjudgment, and also
// duplicates "prove_goal marks the last goal -> auto-finish", so by default it is not given to any agent; bind manually when needed.
var defaultUnbound = map[string]bool{"goal_met": true}

// BuiltinToolSeeds deduplicates and merges each agent's built-in toolset into a seed list: tools with the same name (e.g., list_assets
// present in multiple agents) merge into one entry, with Agents as the union; tools in defaultUnbound are forced to bind to empty.
func BuiltinToolSeeds() []ToolSeed {
	byAgent := builtinToolsByAgent()
	order := []string{"mainagent", "goals", "planner", "worker", "auto", "pentest"}

	type acc struct {
		tool   actool.CoreTool
		agents []string
	}
	m := map[string]*acc{}
	var keys []string
	for _, ak := range order {
		for _, t := range byAgent[ak] {
			a, ok := m[t.Name()]
			if !ok {
				a = &acc{tool: t}
				m[t.Name()] = a
				keys = append(keys, t.Name())
			}
			a.agents = append(a.agents, ak)
		}
	}

	out := make([]ToolSeed, 0, len(keys))
	for _, k := range keys {
		a := m[k]
		agents := a.agents
		if defaultUnbound[k] {
			agents = []string{} // enters the catalog, can be bound manually, but is not given to any agent by default (store [] rather than null, consistent with other tools)
		}
		out = append(out, ToolSeed{
			Key:    k,
			Desc:   a.tool.Description(),
			Schema: a.tool.InputSchema(),
			Agents: agents,
		})
	}
	return out
}

// ToolResolve, if set, post-processes an agent's fully-assembled tool list against
// the DB tools table: it drops tools not bound to this agent (or globally disabled)
// and wraps the rest so the model sees the DB-overridden description/schema and
// default parameters get injected. Tools with no matching DB row (MCP/skill/host tools like
// traffic) pass through untouched. nil = tools unchanged. Wired in server/assembly.go.
var ToolResolve func(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool

// DecorateTool wraps t so Description()/InputSchema() report the DB overrides and
// Call() injects scalar parameter defaults (from schema's "default" props) whenever
// the model omitted them. Name/Prompt/permission/scheduler flags delegate to t, so
// the tool's identity and handler are unchanged. Empty desc/schema fall back to t's.
func DecorateTool(t actool.CoreTool, desc string, schema map[string]any) actool.CoreTool {
	if desc == "" {
		desc = t.Description()
	}
	if len(schema) == 0 {
		schema = t.InputSchema()
	}
	return &overriddenTool{CoreTool: t, desc: desc, schema: schema}
}

// overriddenTool is a CoreTool decorator: it embeds the original (so all behavioral
// methods — Prompt/IsReadOnly/IsConcurrencySafe/CheckPermissions/Name — delegate)
// and overrides only the model-facing description/schema plus default injection.
type overriddenTool struct {
	actool.CoreTool
	desc   string
	schema map[string]any
}

func (o *overriddenTool) Description() string         { return o.desc }
func (o *overriddenTool) InputSchema() map[string]any { return o.schema }

func (o *overriddenTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	return o.CoreTool.Call(ctx, injectDefaults(in, o.schema), tc)
}

// injectDefaults fills scalar parameter defaults declared in the (possibly edited)
// schema into the input JSON whenever the model omitted the field or left it empty/
// null. Structure (names/types/required) is untouched — only defaults are merged in.
func injectDefaults(in json.RawMessage, schema map[string]any) json.RawMessage {
	defs := scalarDefaults(schema)
	if len(defs) == 0 {
		return in
	}
	m := map[string]json.RawMessage{}
	if len(in) > 0 {
		if err := json.Unmarshal(in, &m); err != nil {
			return in // non-object input: don't touch it
		}
	}
	changed := false
	for k, dv := range defs {
		if cur, ok := m[k]; !ok || isEmptyJSON(cur) {
			m[k] = dv
			changed = true
		}
	}
	if !changed {
		return in
	}
	b, err := json.Marshal(m)
	if err != nil {
		return in
	}
	return b
}

// scalarDefaults extracts properties[k]["default"] for scalar params (string/
// integer/number/boolean). Array/object defaults are skipped: merging them is
// ambiguous and not worth the surprise.
func scalarDefaults(schema map[string]any) map[string]json.RawMessage {
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return nil
	}
	out := map[string]json.RawMessage{}
	for name, raw := range props {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		dv, ok := p["default"]
		if !ok || dv == nil {
			continue
		}
		switch p["type"] {
		case "string", "integer", "number", "boolean":
			if b, err := json.Marshal(dv); err == nil {
				out[name] = b
			}
		}
	}
	return out
}

func isEmptyJSON(raw json.RawMessage) bool {
	s := string(raw)
	return s == "null" || s == `""`
}
