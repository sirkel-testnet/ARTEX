package agent

import (
	"context"

	"github.com/Autumn-27/artex/db"
)

// FindingRecorder is injected by the host; agents never synthesize or copy
// evidence bodies themselves. Its implementation owns the atomic write.
type FindingRecorder interface {
	Record(context.Context, db.RecordFindingInput, []db.TrafficRef) (*db.RecordedFinding, error)
}

// Tool-use guidance is appended without replacing the user's editable prompt.
// It does not require capture or claim that unavailable traffic tools exist.
const findingTrafficGuidance = "\n\n**Traffic evidence for findings (optional)**: When reporting a finding with report_finding, if you have reviewed HTTP requests/responses and confirmed that they support the finding, bind their real IDs in reproduction order using traffic_refs. Use hostnames and timestamps only to filter candidates; do not infer an association. For non-HTTP findings such as TCP, when traffic was not captured, or when no exact match exists, omit the field or pass []. Keep other verifiable evidence, such as command output and logs, in evidence, and consider explaining why traffic was not bound. Do not guess IDs or repeat probing just to capture packets."

func (t *ToolSet) SetFindingRecorder(r FindingRecorder)   { t.findingRecorder = r }
func (w *Worker) SetFindingRecorder(r FindingRecorder)    { w.findingRecorder = r }
func (p *Planner) SetFindingRecorder(r FindingRecorder)   { p.findingRecorder = r }
func (m *MainAgent) SetFindingRecorder(r FindingRecorder) { m.findingRecorder = r }
