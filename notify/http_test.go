package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// This file covers HTTP-layer error classification for doJSON.
//
// Why test separately: each channel adapter only handles the platform's own business error codes (DingTalk errcode,
// Feishu code, Telegram ok field), while the **HTTP layer** classification is handled uniformly by doJSON,
// These are two independent lines of defense. Without this one, a relay gateway returning 503 would be treated as a permanent failure,
// Directly give up retrying; while a 403 is treated as retryable, wasting three backoff rounds.

func replyServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDoJSONClassifiesHTTPStatus(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		permanent bool
	}{
		{"200 success is not an error", 200, false},
		{"429 rate limit is retryable", 429, false},
		{"408 request timeout is retryable", 408, false},
		{"500 server error, retryable", 500, false},
		{"502 gateway error is retryable", 502, false},
		{"503 service unavailable, retryable", 503, false},
		{"400 parameter error, permanent failure", 400, true},
		{"401 authentication failure, permanent failure", 401, true},
		{"403 forbidden, permanent failure", 403, true},
		{"404 address does not exist, permanent failure", 404, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := replyServer(t, tc.status, `{"detail":"upstream says no"}`)
			_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
			if tc.status < 300 {
				if err != nil {
					t.Fatalf("2xx should not report an error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Non-2xx should error")
			}
			if got := IsPermanent(err); got != tc.permanent {
				t.Fatalf("HTTP %d permanent determination error: expected %v got %v (%v)",
					tc.status, tc.permanent, got, err)
			}
			// The status code must appear in the error, otherwise the user cannot tell whether they misconfigured it or the peer is down.
			// Assert the number rather than Go's English StatusText: this package's messages are in Chinese
			// (consistent with the rest of the project), numbers are the language-independent, stably assertable part.
			if !strings.Contains(err.Error(), strconv.Itoa(tc.status)) {
				t.Errorf("Error message should include HTTP status code %d, got %v", tc.status, err)
			}
		})
	}
}

// TestDoJSONIncludesResponseSnippet covers snippet: the peer's returned error description must be brought back,
// Otherwise the user only knows "failed" and does not know why the other side rejected it.
func TestDoJSONIncludesResponseSnippet(t *testing.T) {
	srv := replyServer(t, 400, `{"error":"invalid webhook token"}`)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("Should error")
	}
	if !strings.Contains(err.Error(), "invalid webhook token") {
		t.Errorf("The error message should carry back the peer's explanation, got %v", err)
	}
}

// TestDoJSONSnippetIsSingleLineAndBounded constrains the shape of snippet:
// Its peer response goes verbatim into the last_error column and the frontend table; multiline/overlong content breaks layout and payloads.
func TestDoJSONSnippetIsSingleLineAndBounded(t *testing.T) {
	// A response with newlines, tabs, and 5000-character overly long content.
	long := strings.Repeat("x", 5000)
	srv := replyServer(t, 500, "line1\nline2\r\n\tline3 "+long)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("Should error")
	}
	msg := err.Error()
	if strings.ContainsAny(msg, "\r\n\t") {
		t.Errorf("Error message should be collapsed into one line, got %q", msg)
	}
	// snippet is capped at 200 characters + a fixed prefix; the total must be far smaller than the original response.
	if len(msg) > 400 {
		t.Errorf("Error message too long (%d bytes), should be truncated by snippet: %q", len(msg), msg)
	}
}

// TestDoJSONRejectsOversizedResponse confirms reads are capped: when the peer returns abnormally oversized content
// Cannot read the entire response into memory (every delivery history entry stores a copy of last_error).
func TestDoJSONRejectsOversizedResponse(t *testing.T) {
	huge := strings.Repeat("A", 1<<20) // 1 MiB
	srv := replyServer(t, 400, huge)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("Should error")
	}
	if len(err.Error()) > 400 {
		t.Errorf("Oversized response should be read with a length limit and truncated, error message length %d", len(err.Error()))
	}
}
