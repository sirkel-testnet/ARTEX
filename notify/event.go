package notify

// Snapshot is the contract for the notification_events.snapshot JSONB column. The writer is the db layer's
// Vulnerability persistence transaction; readers are the server-layer delivery engine and filter matching. It is defined in this package because it is
// Payload of the "notification domain": db only handles serialization and does not understand field meanings.
//
// Why redundantly store vulnerability fields instead of querying them again at render time: vulnerabilities may later be renamed, have their severity changed, or have their status changed,
// And the push content should reflect the conclusion **at the time of the incident**—a retrospective lookup would get the one "changed to low after the fact"
// Dangerously misleading. Also, fan-out and rendering therefore don't need to JOIN the three tables findings/tasks/assets.
type Snapshot struct {
	// Event types: finding_created / finding_status_changed
	Kind      string  `json:"kind"`
	FindingID int64   `json:"finding_id"`
	TaskID    int64   `json:"task_id"`
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name"`
	Severity  string  `json:"severity"`
	Summary   string  `json:"summary"`
	AssetIDs  []int64 `json:"asset_ids"`
	// Non-empty only when kind=finding_status_changed.
	FromStatus string `json:"from_status,omitempty"`
	ToStatus   string `json:"to_status,omitempty"`
}

// Item is a vulnerability to be pushed, for channel rendering.
type Item struct {
	FindingID int64
	Name      string
	VulnClass string
	Severity  string
	Summary   string
	// Assets is the parsed asset display name (e.g., domain/IP). Filled in by the server layer—
	// This package doesn't touch the database, so it can't get the name.
	Assets []string
	// DetailURL is the vulnerability detail backlink; empty means public_base_url is not configured, and it is omitted during rendering.
	DetailURL string
	// Dedicated to status change events; when both are non-empty, renders as "Pending -> Fixed".
	FromStatus string
	ToStatus   string
}

// IsStatusChange reports whether the item is a status change event.
func (i Item) IsStatusChange() bool { return i.FromStatus != "" || i.ToStatus != "" }

// Title returns the display title of the entry: prefer the manually named name, fall back to the vulnerability type vulnclass,
// When both are empty, use a placeholder—never output an empty title.
func (i Item) Title() string {
	if i.Name != "" {
		return i.Name
	}
	if i.VulnClass != "" {
		return i.VulnClass
	}
	return "(Untitled finding)"
}

// Message is the complete content of a single channel send.
type Message struct {
	// When pushing a single item, the length is 1; for a digest push, it is the entire batch.
	// An empty slice is invalid; the caller must ensure at least one entry.
	Items []Item
	// When Batch=true, render as a summary message (use a different title, include the time window and count).
	Batch bool
	// WindowMinutes is the aggregation period (minutes), used only when Batch=true for the text "last N minutes".
	// Deliberately passed in explicitly via config rather than computing time.Since at render time: rendering stays deterministic, making it testable.
	WindowMinutes int
	// HomeURL is the platform panel address (global public_base_url); if empty, no panel entry is included.
	HomeURL string
}
