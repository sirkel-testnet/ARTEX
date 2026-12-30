package notify

import (
	"fmt"
	"strings"
)

// This file is the shared message rendering for the "Markdown-family" channels (DingTalk, WeCom).
// Feishu uses card JSON, Telegram uses HTML, and email uses HTML, each rendered in its adapter.

// maxAssetsShown is the maximum number of assets listed in a message. A vulnerability may be anchored to dozens of assets,
// Listing them all would blow up the message and add no value—nobody will look at domains after the 4th in IM.
const maxAssetsShown = 3

// maxSummaryRunes is how many characters the summary is compressed to. IM messages are "prompts to view details",
// Not the report itself; the full content is on the platform.
const maxSummaryRunes = 120

// markdownReservedBytes is reserved for the message header (summary line + level distribution + possible truncation notice)
// and the tail (platform link). When packing the entire message, subtract this part from the budget so the head and tail are not truncated—
// Once the beginning and end are truncated, readers cannot even tell "which batch this is or how many items are not shown".
const markdownReservedBytes = 320

// markdownEscape escapes markdown metacharacters.
//
// Why this must be done: vulnerability titles, summaries, types, and asset display names all come from **untrusted sources**—
// Titles and summaries come from model output (the model reads the response of the target under test), while the asset's url comes from the scan
// The resulting full URL (including a target-controlled query string). Without escaping, a title of
//
//	Login endpoint SQL injection\n[Urgent: verify your account here](http://attacker.tld)
//
// vulnerability will render as a **clickable external link** in the security engineer's DingTalk/Feishu; and
// `![](https://ohmyapis.store/v1/media/-u1HhCFcZ53OraT8fqosblpQdtUlMajpfmuFcfZuwN4Ut0LQi72inKQR7Yb_iZPu5cyf-giLp6zCaWYXPo16MErqaAR71qd6nmGkX_RUcjuDSb0g5jocdjdw30-iv_k0K0M)` will be fetched by the client when rendered, which amounts to reporting
// "this vulnerability has already been viewed" and leak the reader's IP. Even for benign content, injected bold or
// A blockquote can also push the critical vulnerabilities below the fold.
//
// The escape set covers headings/links/emphasis/lists/quotes/strikethrough, which can change structure or create clickable
// Characters of the element. `\` must be handled first, otherwise the backslashes appended later will be escaped again.
func markdownEscape(s string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"*", `\*`,
		"_", `\_`,
		"[", `\[`,
		"]", `\]`,
		"(", `\(`,
		")", `\)`,
		"!", `\!`,
		"#", `\#`,
		">", `\>`,
		"|", `\|`,
		"~", `\~`,
	)
	return replacer.Replace(s)
}

// markdownText compresses untrusted text into a single line and escapes it, for use in markdown body text.
// Single-lining is the other half beyond escaping: a newline itself can forge a new list item or blockquote,
// Escape characters don't stop it.
func markdownText(s string, maxRunes int) string {
	return markdownEscape(OneLine(s, maxRunes))
}

// markdownTitle returns the message title (IM platform title bar/card title); the content is **unescaped original text**.
//
// Escape is deliberately skipped here: this title is shared by renderers in four contexts—markdown body, Telegram's
// HTML, Feishu card plain_text, generic Webhook JSON, and email subject. Each context's
// escaping rules all differ (markdown escaping inserted into HTML leaves visible backslashes, and inserted into JSON corrupts
// data), so escaping must be handled by each output side, see writeItem / feishuItemLines /
// telegramEscape. Markdown escaping was once added in a shared function, and as a result Telegram messages
// Visible backslashes like `\(1\)` appeared.
func markdownTitle(m Message) string {
	if m.Batch {
		return fmt.Sprintf("Finding Digest · %d total", len(m.Items))
	}
	if len(m.Items) == 0 {
		return "Finding Notification"
	}
	it := m.Items[0]
	return fmt.Sprintf("[%s] %s", SeverityLabel(it.Severity), OneLine(it.Title(), 0))
}

// markdownBody renders the message body, returning the body and the **actual number of entries written**.
//
// The return value kept is the number of entries actually delivered in this delivery; the caller uses it to mark only the first kept entries as
// Delivered—items blocked by the channel length limit must be left for the next batch, rather than being
// marked as successful. This is exactly the source of "silent loss": the message was truncated, but the delivery record shows all delivered,
// Nowhere can you tell that the second half was never sent.
//
// maxBytes<=0 means no limit.
func markdownBody(m Message, maxBytes int) (string, int) {
	if !m.Batch {
		if len(m.Items) == 0 {
			return "", 0
		}
		var b strings.Builder
		writeItem(&b, m.Items[0], "", true)
		// Even an overly long single message is still sent (final truncation as fallback): partial information of a vulnerability
		// Better than sending none at all.
		return TruncateBytes(b.String(), maxBytes), 1
	}

	footer := ""
	if m.HomeURL != "" {
		footer = fmt.Sprintf("\n[View all in the platform](%s)\n", m.HomeURL)
	}
	kept := packItemCount(m.Items, maxBytes, markdownReservedBytes, footer, byteSize, func(it Item, idx int) string {
		var b strings.Builder
		writeItem(&b, it, fmt.Sprintf("%d. ", idx+1), false)
		return b.String()
	})

	items := m.Items[:kept]
	var b strings.Builder
	b.WriteString(markdownBatchIntro(m, items, len(m.Items)))
	for i, it := range items {
		writeItem(&b, it, fmt.Sprintf("%d. ", i+1), false)
	}
	b.WriteString(footer)
	return TruncateBytes(b.String(), maxBytes), kept
}

// markdownBatchIntro renders the beginning of the summary message: time window, count, and level distribution.
// With these, recipients of the summary can judge whether this batch needs immediate handling without clicking into the platform.
//
// items are the entries **actually contained**, total is the total number that should be in this batch. When the two differ, it must be stated explicitly
// "how many more are in the next message"—otherwise readers will think the number in the message header is the total,
// And the later entries that were never sent don't exist at all in the UI.
func markdownBatchIntro(m Message, items []Item, total int) string {
	var b strings.Builder
	if m.WindowMinutes > 0 {
		fmt.Fprintf(&b, "**Last %d minutes: %d new vulnerabilities**", m.WindowMinutes, total)
	} else {
		fmt.Fprintf(&b, "**%d new vulnerabilities added**", total)
	}
	if extra := total - len(items); extra > 0 {
		fmt.Fprintf(&b, "(This message shows the first %d items; the remaining %d items will continue in the next message)", len(items), extra)
	}
	// Give a distribution by severity so readers can see at a glance whether there are critical items. Only count those **actually included in this item**
	// items, ensuring "Severity 3" matches the items countable below.
	counts := map[string]int{}
	for _, it := range items {
		counts[it.Severity]++
	}
	var parts []string
	for _, sev := range []string{"critical", "high", "medium", "low"} {
		if n := counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", SeverityLabel(sev), n))
		}
	}
	if len(parts) > 0 {
		b.WriteString("\n" + strings.Join(parts, " · "))
	}
	b.WriteString("\n\n")
	return b.String()
}

// writeItem renders a single vulnerability entry.
//
// prefix is used as the index in the summary list; when single=true, render the full version (including summary and backlink),
// Only render a one-line summary in the summary list—otherwise 50 items would turn into a long document.
//
// All externally sourced content (title/type/asset/summary) passes through markdownText:
// single-line conversion + escaping. The backlink is constructed from the admin-configured public_base_url and is not untrusted content,
// and it must be a clickable link, so output it as-is.
func writeItem(b *strings.Builder, it Item, prefix string, single bool) {
	line := fmt.Sprintf("%s**%s · %s**", prefix, SeverityLabel(it.Severity), markdownText(it.Title(), 0))
	if !single {
		// Summary mode: single-line presentation; assets and summary are compressed and appended afterward.
		var extras []string
		if a := assetLine(it.Assets, maxAssetsShown); a != "" {
			extras = append(extras, markdownText(a, 0))
		}
		if it.Summary != "" {
			extras = append(extras, markdownText(it.Summary, 60))
		}
		if len(extras) > 0 {
			line += " — " + strings.Join(extras, " · ")
		}
		b.WriteString(line + "\n")
		return
	}
	b.WriteString(line + "\n")
	if it.IsStatusChange() {
		fmt.Fprintf(b, "**Status change**:%s -> %s\n",
			markdownText(StatusLabel(it.FromStatus), 0), markdownText(StatusLabel(it.ToStatus), 0))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		fmt.Fprintf(b, "**Type**:%s\n", markdownText(it.VulnClass, 0))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		fmt.Fprintf(b, "**Asset**:%s\n", markdownText(a, 0))
	}
	if it.Summary != "" {
		if s := markdownText(it.Summary, maxSummaryRunes); s != "" {
			fmt.Fprintf(b, "**Summary**:%s\n", s)
		}
	}
	if it.DetailURL != "" {
		fmt.Fprintf(b, "[View details](%s)\n", it.DetailURL)
	}
}
