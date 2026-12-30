package notify

import (
	"strings"
	"unicode/utf8"
)

const ellipsis = "…"

// TruncateBytes truncates s to at most max bytes, ensuring the result is valid UTF-8 and does not split a character.
//
// Why it must be split at character boundaries: WeCom group bot markdown has a hard limit of 4096 **bytes** (not
// character count), while a Chinese character is 3 bytes. Slicing directly by bytes can cut a Chinese character in half, producing invalid
// UTF-8—the platform either rejects the whole message or displays it as garbled boxes. The approach here is to first start from the budget position
// Back up to the nearest rune start byte (utf8.RuneStart identifies continuation bytes 0b10xxxxxx).
//
// max<=0 means unlimited. Append an ellipsis after truncation unless max is too small to fit the ellipsis.
func TruncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	budget := max - len(ellipsis)
	suffix := ellipsis
	if budget < 0 {
		// max is shorter than the ellipsis: skip the ellipsis and just truncate, so the result doesn't exceed max.
		budget = max
		suffix = ""
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// OneLine collapses multi-line text into a single line: fold all whitespace, then truncate by character count.
// Title line for IM messages — summaries often contain newlines, which break the layout if inserted directly into tables/headings.
// max<=0 means no length limit.
func OneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return TruncateRunes(s, max)
}

// TruncateRunes truncates s to no more than max characters (not bytes), appending an ellipsis when exceeded.
// max<=0 means no limit.
//
// The difference from TruncateBytes is the platform convention: WeCom limits by bytes, Telegram limits by character count.
// Using the wrong unit won't error; it just makes messages get cut far shorter than expected (1 Chinese character = 3 bytes,
// Splitting 4096 by bytes leaves only about 1365 characters), so both functions must be kept and chosen per channel.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + ellipsis
}

// TruncateHTML truncates an HTML fragment by character count and guarantees no half-cut tags are produced.
//
// Directly truncating HTML by characters can cut out a broken tag like `<a href="htt`, and the platform parser will either
// either reject the whole message with an error, or swallow the following body as an attribute value. The approach here is: truncate by character first,
// Then check whether the tail has an unclosed `<`; if so, back up to before it.
//
// Do not balance tags (completing </b> etc.): Telegram's HTML parser auto-closes unclosed tags,
// Implementing balancing yourself would require handling quotes in attributes, comments, and self-closing tags — the complexity is out of proportion to the benefit.
func TruncateHTML(s string, max int) string {
	if max <= 0 || len([]rune(s)) <= max {
		return s
	}
	cut := TruncateRunes(s, max)
	// If the tail is a fragment starting with `<` (no `>` after the last `<`), fall back to before `<`.
	if lt := strings.LastIndex(cut, "<"); lt >= 0 && !strings.Contains(cut[lt:], ">") {
		cut = cut[:lt]
	}
	// If the tail is a truncated HTML entity (e.g. `&amp;` cut to `&amp`), it must likewise be rolled back.
	// An entity fragment in a parser that only recognizes entities can cause the **whole message** to be rejected—a single over
	// Summary messages hitting the length limit are common anyway; it's not worth dropping the entire notification for this.
	if amp := strings.LastIndex(cut, "&"); amp >= 0 && !strings.Contains(cut[amp:], ";") {
		cut = cut[:amp]
	}
	return cut
}

// packItemCount calculates how many items fit **completely** within the budget, so summary messages can be packed as whole items.
//
// Why truncate per entry rather than rendering the full digest and then truncating: truncation would make the latter entries vanish into thin air,
// while their delivery records are still marked as delivered—not visible in the message or in the delivery history,
// The vulnerability is gone just like that. After packing whole entries, entries that don't fit stay in the store and become the next batch,
// The kept value returned to the caller is the actual number of deliveries for this message.
//
// Parameters: maxSize<=0 means unlimited; reserve is the amount reserved for the message header/footer;
// size handles measurement (platforms differ: WeCom/DingTalk count bytes, Telegram counts characters—
// Using the wrong metric won't error; it will only compress Chinese messages to far below the limit);
// render renders the idx-th item into its actual text—length varies by content and cannot be estimated.
//
// Return at least 1 (as long as there are still entries). Even when a single entry is extremely long, this entry must still be sent, and the caller's
// Final truncation as a fallback, otherwise one oversized vulnerability would permanently stall the whole batch.
func packItemCount(items []Item, maxSize, reserve int, footer string, size func(string) int, render func(Item, int) string) int {
	if maxSize <= 0 {
		return len(items)
	}
	budget := maxSize - reserve - size(footer)
	if budget < 0 {
		budget = 0
	}
	used := 0
	for i, it := range items {
		used += size(render(it, i))
		if used > budget && i > 0 {
			return i
		}
	}
	return len(items)
}

// byteSize / runeSize are the two measurement units for packItemCount, named to avoid call sites
// A bare func(s string) int closure appears; otherwise it is hard to tell at a glance which convention is used.
func byteSize(s string) int { return len(s) }
func runeSize(s string) int { return utf8.RuneCountInString(s) }

// assetLine renders the asset list as a single display line; when more than limit items, it omits the rest and notes the total.
// A vulnerability may be anchored to dozens of assets; listing them all would flood the message.
func assetLine(assets []string, limit int) string {
	if len(assets) == 0 {
		return ""
	}
	if limit <= 0 || len(assets) <= limit {
		return strings.Join(assets, ", ")
	}
	return strings.Join(assets[:limit], ", ") + " etc. " + itoa(len(assets)) + " items"
}

// itoa is a short alias for strconv.Itoa, used only for concatenating display text to avoid importing strconv everywhere.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
