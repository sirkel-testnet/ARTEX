package agent

import (
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

const findingIDGuidance = "**Vulnerability ID convention**: finding_id is the independent vulnerability record ID; finding_node_id is the exploration node ID. The id in list_findings / list_task_findings / node_detail / get_task_node_detail remains the exploration node ID; read the independent ID from the finding_id returned in the same response. get_finding_traffic / bind_finding_traffic use the independent finding_id. The finding_id parameter of the legacy update_finding_report still takes finding_node_id. Do not use the number on the first line of report_finding for evidence tools, and do not guess other numbers after encountering an ID error."

// The server supplies the persisted setting. A missing setting/host is off.
// Consulted at assembly and again on writes so an already-running session
// cannot keep binding after the user switches the feature off.
var FindingTrafficBindingEnabled func() bool

func findingTrafficBindingEnabled() bool {
	return FindingTrafficBindingEnabled != nil && FindingTrafficBindingEnabled()
}

// Applied after ToolResolve: user descriptions and prompts remain intact, while
// all actual reporters (including Planner and custom chat agents) see the same
// API contract. Disabled/unbound tools are never reintroduced here.
func findingWorkflowTools(agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, string) {
	if !findingTrafficBindingEnabled() {
		out := make([]actool.CoreTool, 0, len(tools))
		for _, tool := range tools {
			if tool.Name() == "bind_finding_traffic" {
				continue
			}
			if agentKey == "reporter" && (tool.Name() == "traffic_search" || tool.Name() == "traffic_get" || tool.Name() == "traffic_blob") {
				continue
			}
			switch tool.Name() {
			case "report_finding", "add_hint", "add_task_hint":
				// Work on a copy: toggling back on must restore the original schema.
				raw, _ := json.Marshal(tool.InputSchema())
				var schema map[string]any
				if json.Unmarshal(raw, &schema) == nil {
					stripTrafficParameters(schema)
					tool = DecorateTool(tool, tool.Description(), schema)
				}
			}
			out = append(out, tool)
		}
		return out, ""
	}
	out := append([]actool.CoreTool(nil), tools...)
	has := map[string]bool{}
	for i, tool := range out {
		has[tool.Name()] = true
		note := ""
		switch tool.Name() {
		case "report_finding":
			note = "\nBy default, the report Agent verifies and binds traffic before writing the report. The reporter keeps verification commands, key output, existing real traffic IDs and their purposes in evidence for the report Agent to verify against execution records; no need to capture extra packets for binding. Compatible with explicit immediate binding: traffic_refs or evidence_hint_id can submit already-verified references; the latter reads the structured references of the hint specified in this task; if either is invalid, this entire report submission fails. TCP / packet-less cases do not need these optional parameters. The returned finding_id and finding_node_id represent the independent record and the exploration node, respectively."
		case "add_hint", "add_task_hint":
			note = "\nWhen handing off a confirmed vulnerability, keep the ID, purpose, description, and order of verified traffic in the corresponding hint's traffic_refs (single entry at top level, batch entries in the corresponding hints element), and in text explain the specific vulnerability it proves. The caller must not hand off only text and discard existing traffic references. Unverified candidates must not be passed as evidence."
		case "get_finding_traffic", "bind_finding_traffic", "list_findings", "list_task_findings", "node_detail", "get_task_node_detail", "update_finding_report":
			note = findingIDGuidance
		}
		if note != "" {
			out[i] = DecorateTool(tool, tool.Description()+note, tool.InputSchema())
		}
	}
	guidance := ""
	if has["report_finding"] || has["add_task_hint"] || has["add_hint"] {
		guidance = "\n\n**Traffic evidence handoff (optional)**: Automatic binding is done by the report Agent by default, after the finding is stored and before the report is written. The reporter should keep verification commands, key output, existing real traffic IDs and their purposes in evidence, and include intent_id in the task, so the report Agent can trace them; there is no need to capture extra packets just for binding. When Auto / Planner reports on your behalf, do not discard the executor's existing references. add_hint / add_task_hint can hand off via traffic_refs; explicit immediate binding is still compatible with report_finding's traffic_refs / evidence_hint_id. TCP or packet-less cases are registered normally; never guess IDs, and never re-probe just to fill in packets."
		if has["add_task_hint"] && !has["add_hint"] {
			guidance += "\nWhen a platform conversation has no task context, do not call report_finding directly; use add_task_hint to hand off to the existing corresponding task, let the task Agent register it, and verify the result with list_task_findings."
		}
		if has["prove_goal"] || has["goal_met"] {
			guidance += "\nBefore determining goal completion, first complete reporting/handover of the evidence already available in this run. Do not end the task or cancel the Worker merely because a text vulnerability has been registered while evidence handover is not yet complete; if there is no packet, do not require waiting or force packet capture."
		}
	}
	if has["update_finding_report"] && has["bind_finding_traffic"] && has["get_finding_traffic"] {
		guidance += "\n\n**Auto-associate traffic before reporting (enabled)**: You are responsible for verifying and binding traffic for this triggered vulnerability, then writing the report. First obtain the explicit finding_id and finding_node_id from the JSON returned by report_finding or from get_task_node_detail / list_task_findings. Read the vulnerability details, the execution records of the corresponding intent, and the existing evidence list, prioritizing the real IDs handed over by the reporter. If this verification is HTTP and the traffic tool is available, use traffic_search to filter candidates, then use traffic_get to verify one by one that the request/response actually supports the vulnerability; domain and time are only for filtering and do not prove attribution. Associate the confirmed evidence in reproduction order using bind_finding_traffic(finding_id, traffic_refs), choose baseline / proof / verification / supporting and explain the purpose. You may only operate on this vulnerability; do not create vulnerabilities repeatedly or re-probe the target. After successful binding, call get_finding_traffic again to obtain the latest version, read the required body, then pass the version actually read as evidence_version to update_finding_report (its finding_id parameter still uses finding_node_id). No need to append existing bindings repeatedly. For TCP, not collected, tool unavailable, or no exact match, skip automatic binding, write the report normally based on textual/command evidence and explain the reason; do not guess just to complete the traffic list. Do not claim success if binding fails; retain existing evidence and explain the reason for not binding in the report."
	}
	if guidance != "" || has["get_finding_traffic"] || has["update_finding_report"] {
		guidance += findingIDGuidance
	}
	return out, guidance
}

func stripTrafficParameters(schema map[string]any) {
	props, _ := schema["properties"].(map[string]any)
	delete(props, "traffic_refs")
	delete(props, "evidence_hint_id")
	if required, ok := schema["required"].([]any); ok {
		kept := required[:0]
		for _, key := range required {
			if key != "traffic_refs" && key != "evidence_hint_id" {
				kept = append(kept, key)
			}
		}
		schema["required"] = kept
	}
	if hints, ok := props["hints"].(map[string]any); ok {
		if items, ok := hints["items"].(map[string]any); ok {
			stripTrafficParameters(items)
		}
	}
}

// HintTrafficSchema is shared by the task-local and cross-task hint tools.
func HintTrafficSchema() map[string]any {
	return map[string]any{"type": "array", "description": "Optional: verified traffic references corresponding to specific vulnerabilities in this prompt, order preserved; after handoff, report_finding can pass evidence_hint_id to carry these references.", "items": obj(map[string]any{"traffic_id": str("Real traffic ID"), "role": str("baseline / proof / verification / supporting"), "note": str("What conclusion this traffic supports")}, "traffic_id")}
}

func (t *ToolSet) findingRefsFromHint(hintID int64, explicit []db.TrafficRef) ([]db.TrafficRef, error) {
	if hintID <= 0 {
		return db.NormalizeTrafficRefs(explicit)
	}
	n, err := t.ts.GetNode(hintID) // local store only: inherited hints cannot supply evidence
	if err != nil {
		return nil, err
	}
	if n == nil || n.Kind != db.KindHint {
		return nil, fmt.Errorf("evidence_hint_id=%d must be a hint node of this task (inherited hints cannot be used directly for binding)", hintID)
	}
	var payload struct {
		Refs []db.TrafficRef `json:"traffic_refs"`
	}
	if err := json.Unmarshal(n.Payload, &payload); err != nil {
		return nil, err
	}
	return db.NormalizeTrafficRefs(append(append([]db.TrafficRef{}, explicit...), payload.Refs...))
}
