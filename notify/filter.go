package notify

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Filter is the contract for the notification_channels.filter JSONB column: the filter condition of a channel instance.
// All fields are optional; omitting them means "no filtering" — this is exactly the fallback semantics for malformed configuration, see ParseFilter.
type Filter struct {
	// MinSeverity is the minimum severity threshold (low/medium/high/critical); empty = no threshold.
	MinSeverity string `json:"min_severity"`
	// Empty arrays for TaskIDs / AssetIDs mean unrestricted; non-empty requires the event to intersect with them.
	TaskIDs  []int64 `json:"task_ids"`
	AssetIDs []int64 `json:"asset_ids"`
	// An empty VulnClassInclude means accept all; if non-empty, vulnclass must match any one of the keywords.
	// VulnClassExclude excludes on any keyword match (exclusion takes precedence over inclusion).
	// Matching is case-insensitive substring—safer than regex: a user's regex misconfiguration won't silently disable the channel.
	VulnClassInclude []string `json:"vulnclass_include"`
	VulnClassExclude []string `json:"vulnclass_exclude"`
	// OnStatusChange determines whether this channel receives vulnerability status change events (only meaningful in realtime mode).
	OnStatusChange bool `json:"on_status_change"`
}

// ParseFilter parses the channel filter configuration.
//
// **Never returns an error.** This is a deliberate design choice: malformed filter configuration always degrades to zero values
// Filter (= no filtering = match everything), because for a vulnerability notification system, **an extra push is far better than
// silently miss a high-risk item**. Making parse failures mean "do not push" gives users something that looks configured,
// A channel that actually pushes nothing—this is the worst failure mode.
func ParseFilter(raw []byte) Filter {
	var f Filter
	if len(raw) == 0 {
		return f
	}
	// When parsing fails, f stays at its zero value, i.e. no filtering.
	_ = json.Unmarshal(raw, &f)
	return f
}

// ValidMinSeverity reports whether s is a valid severity threshold (empty string means no threshold).
func ValidMinSeverity(s string) bool {
	if s == "" {
		return true
	}
	_, ok := severityRank[s]
	return ok
}

// Validate validates fields with **restricted values** in the filter config; called when saving a channel.
//
// Why it must be blocked at write time: Match treats an unknown threshold as `rank >= 0`, which is always true—
// That is, if min_severity has a typo ("hgih"), the filter will **silently fail** and become
// "Push all". This aligns with this package's tradeoff of "rather push too much than miss a push" (no misses),
// But the consequence is that users think they are doing tiered pushing, while actually dumping all vulnerabilities into the group,
// and there is no indication that he misconfigured it. This kind of "silent degradation" should be blocked at the entry point.
//
// Note that Validate is only used on the **write** path. The read path still uses ParseFilter's lenient semantics,
// so bad values already present in historical data will not make the entire channel unreadable.
func (f Filter) Validate() error {
	if !ValidMinSeverity(f.MinSeverity) {
		return fmt.Errorf("Invalid minimum level %q; valid options: low / medium / high / critical, or leave empty for no limit", f.MinSeverity)
	}
	return nil
}

// Match determines whether an event should be delivered to a channel with that filter condition.
//
// **never return an error**, for the same reason as ParseFilter: any internal exception is treated as a "match".
// Order of evaluation: event type -> severity threshold -> task/asset scope -> vulnerability type keywords.
func Match(f Filter, s Snapshot) bool {
	// Status change events are only received by channels explicitly enabled. Off by default, because most users
	// "Push" is expected to mean "new vulnerability found", not a running log following every status transition.
	if s.Kind == EventFindingStatusChanged && !f.OnStatusChange {
		return false
	}
	if !AtLeast(s.Severity, f.MinSeverity) {
		return false
	}
	if len(f.TaskIDs) > 0 && !slices.Contains(f.TaskIDs, s.TaskID) {
		return false
	}
	if len(f.AssetIDs) > 0 && !intersectsInt(f.AssetIDs, s.AssetIDs) {
		return false
	}
	// Exclusion takes priority: matching any exclude keyword disqualifies it, even if it also matches the include list.
	if len(f.VulnClassExclude) > 0 && containsAnyFold(s.VulnClass, f.VulnClassExclude) {
		return false
	}
	if len(f.VulnClassInclude) > 0 && !containsAnyFold(s.VulnClass, f.VulnClassInclude) {
		return false
	}
	return true
}

func intersectsInt(a, b []int64) bool {
	// Linear scan is fine for small sets; both sides are on the order of "a few dozen manually selected",
	// The overhead of building a map outweighs the benefit.
	for _, v := range b {
		if slices.Contains(a, v) {
			return true
		}
	}
	return false
}

// containsAnyFold reports whether s contains any keyword in keywords (case-insensitive).
func containsAnyFold(s string, keywords []string) bool {
	lower := strings.ToLower(s)
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
