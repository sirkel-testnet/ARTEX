package notify

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// This file covers two related hardenings:
//   1 The delivery address must not use the server as a springboard to hit internal networks / cloud metadata (SSRF)
//   2 Address validation error messages must not leak credentials from the address
//
// About the test environment: many cases in this package use httptest fake receivers on 127.0.0.1; the guard blocks them by default
// them. So TestMain uniformly enables AllowLocalTargetsEnv, while each SSRF test case below
// Explicitly clear it to assert the **deny-by-default** behavior.

func TestMain(m *testing.M) {
	// Allow regular test cases to connect to a local fake receiver; SSRF cases will temporarily clear it themselves.
	_ = os.Setenv(AllowLocalTargetsEnv, "1")
	os.Exit(m.Run())
}

// TestDialGuardRejectsLoopbackByDefault is the core assertion of SSRF protection:
// Under the default configuration, delivery to a loopback address must be rejected at the **connection layer**.
func TestDialGuardRejectsLoopbackByDefault(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = io.WriteString(w, `{"errcode":0}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "") // Turning off the escape hatch = default behavior
	_, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}})
	if err == nil {
		t.Fatal("By default, delivery to loopback addresses should not be allowed")
	}
	if hit {
		t.Fatal("The request already reached the local service — the guard did not take effect")
	}
	// Error messages should guide users on how to allow it (a local SMTP relay is a valid configuration).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("The rejection message should explain how to explicitly allow it: %v", err)
	}
}

// TestDialGuardAllowsLoopbackWhenOptedIn negative case: after explicitly enabling it, it must work,
// Otherwise legitimate deployments such as local postfix / internal relays would be blanket-broken.
func TestDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}}); err != nil {
		t.Fatalf("After explicitly allowing, delivery should be possible: %v", err)
	}
}

func TestIsBlockedDialIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "::1",
		"169.254.169.254", // Cloud metadata endpoint — the main reason this function exists
		"169.254.1.1", "fe80::1",
		"0.0.0.0", "::",
		"224.0.0.1", "ff02::1",
		"::ffff:127.0.0.1", // IPv4-mapped form must be normalized before checking, otherwise it is a bypass
		"",
	}
	for _, s := range blocked {
		if !isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s should be rejected", s)
		}
	}
	// RFC1918 private networks are **intentionally allowed**: self-hosted internal Mattermost / SMTP relays are a common legitimate use.
	// This assertion locks in this trade-off—if someone casually adds a private-network check in the future, this will fail,
	// This forces a deliberate decision (rather than silently breaking a batch of deployments).
	allowed := []string{"10.0.0.5", "172.16.3.4", "192.168.1.10", "8.8.8.8", "2606:4700::1111"}
	for _, s := range allowed {
		if isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s should be allowed (private networks are common legitimate delivery targets)", s)
		}
	}
}

// TestValidateHTTPURLRejectsLiteralPrivateTargets covers the upfront warning at configuration time:
// A literal IP should be rejected at save time, not wait until the first delivery fails.
func TestValidateHTTPURLRejectsLiteralPrivateTargets(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	for _, raw := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/hook",
	} {
		if err := validateHTTPURL(raw); err == nil {
			t.Errorf("%s should be rejected at the configuration stage", raw)
		}
	}
	// Public and private addresses pass through as usual (private addresses are left to the dial-up stage, where they are not blocked).
	for _, raw := range []string{"https://oapi.dingtalk.com/robot/send", "http://10.0.0.9/hook"} {
		if err := validateHTTPURL(raw); err != nil {
			t.Errorf("%s should pass validation: %v", raw, err)
		}
	}
}

// TestValidateHTTPURLErrorNeverLeaksCredentials is the branch the audit pointed out I missed in the previous round.
//
// When url.Parse **fails**, it returns *url.Error, whose Error() contains the full original address. In the previous round I only
// The error returned by http.Client.Do was redacted, but this spot was missed; and the "permanent failure path" test case added back then
// (file://, gopher://, ftp://) can actually all be parsed successfully by url.Parse, and go through the scheme branch,
// So all green doesn't prove this path is safe—it's a false guarantee.
func TestValidateHTTPURLErrorNeverLeaksCredentials(t *testing.T) {
	cases := []string{
		"http://127.0.0.1/%zz?access_token=" + leakProbeToken,         // Invalid percent escape
		"https://a.example.com:port/x?access_token=" + leakProbeToken, // Port is not numeric
		"http://[::1?access_token=" + leakProbeToken,                  // Unmatched parentheses
	}
	for _, raw := range cases {
		// First confirm that this input **actually** makes url.Parse fail. Without this step, the test case may
		// Silently taking a different branch (that's how the previous round's false guarantee came about).
		if _, err := url.Parse(raw); err == nil {
			t.Errorf("%q should have failed to parse, otherwise this test case does not cover the target branch", raw)
			continue
		}
		err := validateHTTPURL(raw)
		if err == nil {
			t.Errorf("%q should fail validation", raw)
			continue
		}
		assertNoSecret(t, err.Error(), leakProbeToken)
	}
	// Confirm the channel-layer wrapper also does not leak the address.
	t.Setenv(AllowLocalTargetsEnv, "")
	err := (dingTalkChannel{}).Validate(map[string]any{"webhook": cases[0]})
	if err == nil {
		t.Fatal("Invalid address should fail validation")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

// TestEmailDialGuardRejectsLoopbackByDefault covers the dial guard for the SMTP channel.
//
// The email channel used to use a bare net.Dialer, which was the only gap in the entire SSRF protection: if host is set to
// 169.254.169.254 or 127.0.0.1 can be connected to directly, and when the smtp.NewClient handshake fails it will
// The line returned by the peer is wrapped into the error and echoed via last_error by the delivery history API—exactly what other channels
// A half-blind read primitive that has been disabled; the timing difference between "connection refused vs timeout" can still be used to probe ports.
//
// The TestMain of this package globally enables AllowLocalTargetsEnv (many test cases use 127.0.0.1 on
// fake receiver), so this test case must clean it up itself—otherwise it will pass whether the guard is present or not,
// This is exactly why the gap went undetected by any test.
func TestEmailDialGuardRejectsLoopbackByDefault(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "") // Turning off the escape hatch = default behavior
	_, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil {
		t.Fatal("Should not allow delivering mail to loopback addresses by default")
	}
	// The connection should never be established at all: the guard blocks it in the Control hook, so EHLO is never sent.
	if f.sawCommand("EHLO") || f.sawCommand("HELO") {
		t.Fatal("The SMTP session was already established — the guard did not take effect")
	}
	// The error message must guide users on how to allow it (a local postfix relay is a valid configuration).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("The rejection message should explain how to explicitly allow it: %v", err)
	}
}

// TestEmailDialGuardAllowsLoopbackWhenOptedIn is the paired reverse test case: once explicitly enabled
// must be able to deliver normally. Self-hosted internal SMTP / local relay is a very common deployment; the guard must not be one-size-fits-all.
func TestEmailDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("After explicitly allowing it, local SMTP should be able to deliver: %v", err)
	}
	if !f.sawCommand("EHLO") {
		t.Fatal("No EHLO seen — the session was not actually established")
	}
}
