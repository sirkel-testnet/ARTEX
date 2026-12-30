// Package notify provides notification channel adapters for vulnerability findings via IM and email.
//
// Layering: this package is a **leaf package** and depends only on the standard library. It knows nothing about the database or server. Channel configuration
// Passed as map[string]any (corresponding to the notification_channels.config JSONB column),
// The content to be pushed is passed in as Message. The benefit of splitting it this way is that signature calculation, UTF-8 truncation, and filter matching
// The truly error-prone parts can be unit-tested without PostgreSQL; the host only needs to orchestrate on the server side.
//
// Concurrency convention: Channel implementations must be **stateless**. The same Channel instance is shared by multiple channel configurations
// (even multiple bot instances of the same channel) reused concurrently; all credentials are always passed in through the cfg parameter,
// Do not cache things like the webhook URL in the implementation's own fields.
package notify

// Channel type identifier. Its values are also the valid set for notification_channels.kind, defined on the server side
// Allowlist validation (same as findings.status; do not use DB CHECK, to make adding channels easier later).
const (
	KindDingTalk = "dingtalk" // DingTalk custom bot
	KindFeishu   = "feishu"   // Feishu (including Lark) custom bot
	KindWeCom    = "wecom"    // WeCom group bot
	KindWebhook  = "webhook"  // Generic Webhook: custom method/headers/JSON template
	KindTelegram = "telegram" // Telegram Bot API
	KindEmail    = "email"    // SMTP email
)

// Event type, corresponding to notification_events.kind.
const (
	EventFindingCreated       = "finding_created"
	EventFindingStatusChanged = "finding_status_changed"
)

// InitKind is the fallback kind when config.kind is empty.
const InitKind = KindDingTalk

// severityRank maps vulnerability severities to comparable ordinals. Unknown levels return 0, so any
// min_severity setting keeps unknown levels out — when in doubt, don't notify, to avoid alert spam.
var severityRank = map[string]int{
	"low":      1,
	"medium":   2,
	"high":     3,
	"critical": 4,
}

// SeverityRank returns the ordinal of the level; unknown level returns 0.
func SeverityRank(severity string) int { return severityRank[severity] }

// SeverityLabel returns a Chinese severity label with emoji, used for message titles and card coloring.
// Echo unknown levels as-is; do not fabricate.
func SeverityLabel(severity string) string {
	switch severity {
	case "critical":
		return "🔴 Critical"
	case "high":
		return "🟠 High"
	case "medium":
		return "🟡 Medium"
	case "low":
		return "🔵 Low"
	default:
		return severity
	}
}

// StatusLabel translates the disposition status into Chinese for status change messages.
func StatusLabel(status string) string {
	switch status {
	case "pending":
		return "Pending"
	case "in_progress":
		return "In Progress"
	case "confirmed":
		return "Confirmed"
	case "resolved":
		return "Resolved"
	case "fixed":
		return "Fixed"
	case "false_positive":
		return "False Positive"
	case "ignored":
		return "Ignored"
	case "duplicate":
		return "Duplicate"
	case "risk_accepted":
		return "Risk Accepted"
	default:
		return status
	}
}

// AtLeast checks whether severity meets the min threshold. An empty min means no threshold, so it always passes.
// Note that an unknown severity has rank 0 and will be rejected by any non-empty min (see severityRank comment).
func AtLeast(severity, min string) bool {
	if min == "" {
		return true
	}
	return SeverityRank(severity) >= SeverityRank(min)
}
