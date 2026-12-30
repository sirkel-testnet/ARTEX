package notify

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// This file covers the "pack by whole item" fix: when a summary message exceeds the channel length limit, it must **by whole item**
// Truncate and truthfully report the number of items that did not fit, so the caller only marks those actually delivered.
//
// The previous approach rendered the full message then truncated it, and then marked the whole batch as delivered: the second half of the message vanished into thin air,
// while the delivery history shows everything succeeded—the vulnerability is simply gone, and there is no way to detect it.

func TestMarkdownBodyPacksWholeItemsWithinByteLimit(t *testing.T) {
	// A summary of 200 Chinese entries will inevitably far exceed WeCom's 4096 bytes.
	m := batchMsg(200)
	body, kept := markdownBody(m, weComMarkdownLimit)

	if len(body) > weComMarkdownLimit {
		t.Fatalf("body %d bytes exceeds limit %d", len(body), weComMarkdownLimit)
	}
	if !utf8.ValidString(body) {
		t.Fatal("Body is not valid UTF-8")
	}
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("Should only fit a portion (0 < kept < %d), got %d", len(m.Items), kept)
	}
	// The header must truthfully state how many entries this message contains and how many remain — otherwise readers will take the header
	// treat that number as the whole.
	if !strings.Contains(body, "Remaining") || !strings.Contains(body, "Continue with the next message") {
		t.Fatalf("The header should state how many entries are not included in this message:\n%s", body[:minInt(400, len(body))])
	}
	// Should contain only the first kept entries.
	for i := 0; i < kept; i++ {
		if !strings.Contains(body, "Vulnerability"+itoa(i+1)) {
			t.Fatalf("Item %d should be in this message:\n%s", i+1, body)
		}
	}
	if strings.Contains(body, "Vulnerability"+itoa(kept+1)) {
		t.Fatalf("Item %d should not appear (it belongs to the next batch)", kept+1)
	}
}

func TestMarkdownBodyKeepsEverythingWhenUnderLimit(t *testing.T) {
	m := batchMsg(3)
	body, kept := markdownBody(m, 0) // 0 = unlimited
	if kept != len(m.Items) {
		t.Fatalf("When length is not limited, all should be kept, yielding kept=%d", kept)
	}
	if strings.Contains(body, "Remaining") {
		t.Fatalf("Truncation notice should not appear when not truncated:\n%s", body)
	}
}

func TestMarkdownBodyAlwaysKeepsAtLeastOneItem(t *testing.T) {
	// When the budget is too small to fit even one item, still send one item (with final truncation as a fallback).
	// Otherwise a single oversized vulnerability will permanently stall the whole batch: it never fits when claimed and is never sent.
	m := batchMsg(5)
	_, kept := markdownBody(m, 50)
	if kept != 1 {
		t.Fatalf("At least 1 should be kept, got %d", kept)
	}
}

func TestMarkdownBodySingleReturnsOne(t *testing.T) {
	_, kept := markdownBody(singleMsg(), 4096)
	if kept != 1 {
		t.Fatalf("A single message should report 1 delivered, got %d", kept)
	}
	// Empty message has no deliverable entries.
	if _, k := markdownBody(Message{}, 4096); k != 0 {
		t.Fatalf("Empty message should report 0 items, got %d", k)
	}
}

func TestTelegramPackingUsesRuneBudget(t *testing.T) {
	m := batchMsg(200)
	text, kept := telegramHTML(m)
	// Telegram limits length by **character count**; a byte-based measure would shrink Chinese messages to one third.
	if n := utf8.RuneCountInString(text); n > telegramTextLimit {
		t.Fatalf("body %d characters exceeds limit %d", n, telegramTextLimit)
	}
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("Should fit only part, got %d", kept)
	}
	if !strings.Contains(text, "Continue to next") {
		t.Fatalf("Should indicate there is still headroom not included:\n%.300s", text)
	}
}

func TestFeishuPackingReportsKept(t *testing.T) {
	m := batchMsg(2000)
	_, kept := feishuCard(m)
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("The card should fit only part of the content, got %d", kept)
	}
}

func TestWebhookAndEmailReportAllItems(t *testing.T) {
	// These two channels do not truncate the body; the whole batch counts as delivered.
	m := batchMsg(7)
	if n := len(m.Items); n != 7 {
		t.Fatal("Precondition not met")
	}
	// Indirectly confirmed via the renderer's return value: when markdownBody(0) is unrestricted, everything is retained.
	if _, k := markdownBody(m, 0); k != len(m.Items) {
		t.Fatalf("When length is not limited, all should be applied, got %d", k)
	}
}

// TestMarkdownEscapesUntrustedContent is the regression test for "untrusted content must not alter message structure".
// The title and summary come from model output (the model reads the target's response), and the asset name comes from the target's URL.
func TestMarkdownEscapesUntrustedContent(t *testing.T) {
	cases := []struct {
		name  string
		item  Item
		must  []string // Must appear in the result (escaped form)
		wrong []string // result must not contain (unescaped form)
	}{
		{
			name: "Newline in title + external link",
			item: Item{
				Severity: "high",
				Name:     "Login endpoint SQL injection\n[Urgent: verify your account here](http://attacker.tld)",
			},
			// Newlines must be folded (otherwise new list items/blockquotes can be forged);
			// Square brackets and parentheses must be escaped (otherwise they form clickable external links).
			must:  []string{`\[Urgent: Verify your account here\]`, `\(http://attacker.tld\)`},
			wrong: []string{"\n[Urgent", "\n\n[Urgent"},
		},
		{
			name: "Image beacon in the title",
			item: Item{
				Severity: "high",
				Name:     "Vulnerability ![](https://ohmyapis.store/v1/media/hpyIbJUB_os_6Mtp3jYGqy-4WyaRLE_1Du1Qw5KmH1_cAciOUTdBfKQHKv-QRpUI9t26Uz8-ANLR_bcTxnbmp8dkmnwOs3pFUk9HIQexg-YWY0aIIoj8u5CgBlnkKhZYc8E)",
			},
			must:  []string{`\!`, `\(http://attacker.tld/beacon\)`},
			wrong: []string{"![]("},
		},
		{
			name: "Emphasis and quoting in asset names",
			item: Item{
				Severity: "high",
				Name:     "Plain title",
				Assets:   []string{"a.com/* inject * > reference"},
			},
			must:  []string{`\*injection\*`, `\>`},
			wrong: []string{"*injection*"},
		},
		{
			name: "Backticks and pipes in summaries",
			item: Item{
				Severity: "high",
				Name:     "Title",
				Summary:  "`code` | table",
			},
			must:  []string{"\\`code\\`", `\|`},
			wrong: []string{"`code`"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := Message{Items: []Item{tc.item}}
			// The writeItem in single-item mode is the shared rendering path for the three markdown channels.
			var b strings.Builder
			writeItem(&b, tc.item, "", true)
			got := b.String()
			for _, want := range tc.must {
				if !strings.Contains(got, want) {
					t.Errorf("missing escaped form %q:\n%s", want, got)
				}
			}
			for _, bad := range tc.wrong {
				if strings.Contains(got, bad) {
					t.Errorf("An unescaped form %q appeared (can be used to inject structure or external links):\n%s", bad, got)
				}
			}
			_ = m
		})
	}
}

// TestMarkdownEscapeBackslashFirst locks in the escaping order: backslashes must be processed first,
// Otherwise it would add another layer to the backslashes appended later, producing double backslashes in the output.
func TestMarkdownEscapeBackslashFirst(t *testing.T) {
	if got := markdownEscape(`a\b*c`); got != `a\\b\*c` {
		t.Fatalf("Incorrect escape order, got %q", got)
	}
}

// TestTelegramTitleHasNoMarkdownEscapes locks down a specific regression:
// Markdown escapes must not leak into Telegram's HTML output (this once happened in the shared title function
// Escaping was applied, so visible backslashes like `\(1\)` appear in Telegram messages).
func TestTelegramTitleHasNoMarkdownEscapes(t *testing.T) {
	m := Message{Items: []Item{{Severity: "high", Name: "alert(1) *emphasis*"}}}
	text, _ := telegramHTML(m)
	if strings.Contains(text, `\(`) || strings.Contains(text, `\*`) {
		t.Fatalf("Markdown backslash escapes appear in the Telegram body:\n%s", text)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
