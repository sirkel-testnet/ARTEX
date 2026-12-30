package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// allowLocalTargets determines whether messages may be delivered to loopback / link-local addresses.
//
// Deny by default. These address ranges are not where IM bots or public mail servers would appear, and they can
// What it hits is very sensitive: the management port of another service on the same machine, and the metadata endpoint of the cloud environment
// (169.254.169.254, where instance credentials can be read). The delivery address is configured by the admin, but an XSS/CSRF
// a borrowed admin session, or a second person sharing the same JWT, can read the response content back by changing the config
// — doJSON writes the first 200 bytes of a 4xx/5xx response body into last_error, while the delivery history API
// will echo it back, which is a semi-blind read primitive.
//
// But a "local SMTP relay" (postfix on 127.0.0.1:25) is a common configuration for self-hosted email,
// A blanket rule would get people stuck. So leave an explicit escape hatch instead of hardcoding an allow:
// Set ARTEX_NOTIFY_ALLOW_LOCAL=1 to allow it.
//
// Exported as AllowLocalTargetsEnv so tests can explicitly enable it — this package and the server package's
// Test cases heavily use httptest fake receivers on 127.0.0.1; if not enabled, they are all blocked by the guard.
const AllowLocalTargetsEnv = "ARTEX_NOTIFY_ALLOW_LOCAL"

func allowLocalTargets() bool {
	v := strings.TrimSpace(os.Getenv(AllowLocalTargetsEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// isBlockedDialIP reports whether the target IP belongs to an address range that is "not allowed for delivery by default".
//
// Only rejects loopback, link-local (including cloud metadata 169.254.169.254), unspecified, and multicast.
// **Does not reject** RFC1918 private networks: self-hosted Mattermost / SMTP relays on intranets are very common legitimate use cases,
// Blocking them all would make the feature directly unusable in real environments. This trade-off is deliberate—
// The guard must block genuinely sensitive targets without breaking normal deployments too.
func isBlockedDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// IPv4-mapped IPv6 (::ffff:127.0.0.1) must be converted back to IPv4 before checking, otherwise it bypasses the check.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// blockInternalDial is the Control hook of the http.Transport dialer, at **connection establishment time**
// Check the target address.
//
// Why set it at the dial stage instead of only validating when saving configuration: this is the final point where it takes effect.
// It also covers two ways to bypass config validation—DNS rebinding (resolving to a public IP during validation,
// resolving to an internal network on actual connection) and redirects (although we already reject cross-host redirects, same-host redirects
// may still point the path elsewhere).
func blockInternalDial(_, address string, _ syscall.RawConn) error {
	if allowLocalTargets() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("Unable to resolve target address %q", host)
	}
	if isBlockedDialIP(ip) {
		return fmt.Errorf("Refusing to deliver to localhost/link-local address %s (if you really need to deliver to a local service, set %s=1)", ip, AllowLocalTargetsEnv)
	}
	return nil
}

// notifyTransport only adds a dial guard on top of the default Transport.
// Use Clone to preserve all default tuning (connection pool, HTTP/2, timeouts, proxy, etc.),
// Avoid changing other behavior just to add a check.
var notifyTransport = func() *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{}
	}
	clone := t.Clone()
	clone.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: blockInternalDial}).DialContext
	return clone
}()

// httpClient is the client shared by all channel deliveries.
//
// deliberately **does not** reuse the project's global egress proxy (GlobalProxy on the server side): that proxy is for penetration
// The target traffic often uses unstable tunnels, and notification availability should not be held hostage by jitter in the target network.
// IM push can connect directly. Set the timeout to 15 seconds—a peer slower than this is effectively already in a failed state.
//
// Reject cross-host redirects: delivery addresses in this feature are all in the form of 'a fixed endpoint', so normally they won't
// redirect to another host; and these providers' credentials (DingTalk's access_token, WeCom's key, Telegram's
// bot token)**is right in the URL**, following a cross-host redirect is equivalent to handing credentials to the redirect target. Same host
// redirects (e.g. adding a trailing slash) are still allowed.
var httpClient = &http.Client{
	Timeout:   15 * time.Second,
	Transport: notifyTransport,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("Too many redirects")
		}
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("Rejected cross-host redirect (%s -> %s)", via[0].URL.Host, req.URL.Host)
		}
		return nil
	},
}

// respBodyLimit limits the size of the response body read. A misbehaving peer may return huge content, while we only need
// The error code and a short error description are shown in the delivery history.
const respBodyLimit = 8 << 10

// doJSON sends one request and returns the response body (length-limited).
//
// Send an empty body when payload is nil (for GET or platforms that do not require a body).
// Key-value pairs in headers are appended as-is, for custom headers in generic Webhooks.
//
// Error classification is the core responsibility of this function: network-layer failures and 5xx/408/429 are classified as "retryable",
// The remaining 4xx are classified as "permanent failures"—retrying a 403 just logs the same error 3 times.
func doJSON(ctx context.Context, method, url string, headers map[string]string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			// Serialization failure is a local bug (wrong config field type); retrying won't help.
			return nil, Permanent(fmt.Errorf("Failed to construct request body: %w", err))
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		// Invalid URL — most likely the user entered the address wrong; this is a permanent failure.
		// Here too, err must not be passed through: url.Parse error text contains the full address.
		return nil, Permanent(fmt.Errorf("Invalid request URL: %s", redactRequestTarget(url)))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		// Connection refused, DNS failure, timeout—mostly transient faults, handled by backoff retry.
		//
		// Error text must be sanitized before being propagated. Reason: http.Client.Do returns a *url.Error,
		// Its Error() is `Op "Full URL": underlying error`, while for these providers in this feature the credentials **are in the URL**
		// (DingTalk access_token, WeCom key, Feishu hook id, Telegram /bot<token>/).
		// If not masked, credentials will flow along this error string to four places: notification_deliveries
		// the last_error (stored in plaintext), the delivery history API response (**bypassing channel config masking**),
		// Server logs, and the 502 text returned to the frontend by the test-send endpoint.
		return nil, fmt.Errorf("Request failed: %s", redactTransportError(err))
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, respBodyLimit))
	if readErr != nil {
		return nil, fmt.Errorf("Failed to read response: %w", readErr)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	// 429 (rate limit) and 408 (timeout) are worth retrying; other 4xx are configuration or permission issues, so retrying is meaningless.
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout {
		return nil, fmt.Errorf("Remote rate limit or timeout (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("Remote service error (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	return nil, Permanent(fmt.Errorf("Remote server rejected request (HTTP %d): %s", resp.StatusCode, snippet(raw)))
}

// snippet compresses the response body into a short single line for error messages. Responses may contain newlines and lots of whitespace,
// Stuffing it directly into last_error will break the layout of the delivery history page.
func snippet(raw []byte) string {
	return OneLine(string(raw), 200)
}

// redactRequestTarget compresses the delivery address to "scheme://host/..." for error messages.
//
// This is the package's only address redaction convention, deliberately made **coarse enough**: apart from the scheme and host,
// Everything else is discarded. The reason is that there is no "universal and safe" way to determine which part of a URL is a credential:
//
//	DingTalk   credentials in query      /robot/send?access_token=xxx
//	WeCom   credentials in query      /cgi-bin/webhook/send?key=xxx
//	Feishu   credentials are in the **last path segment** /open-apis/bot/v2/hook/<hook_id>
//	Telegram credentials are in the **middle of the path** /bot<token>/sendMessage
//
// To "keep only the useful parts" you have to patch per channel, and missing any one is a credential leak.
// Keeping the host is already enough for troubleshooting (DNS resolution failure, inability to connect, and certificate issues can all be located),
// Which bot exactly is identified by the masked trailing-digits hint in the channel config.
//
// On parse failure, return a fixed placeholder — never echo the raw string back.
func redactRequestTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(unparseable URL)"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// redactTransportError strips the address from transport-layer errors, keeping only the underlying cause.
//
// *url.Error's structure is {Op, URL, Err}; Error() prints the URL too.
// Here we explicitly take the Err field, bypassing its Error() — more reliable than doing string replacement afterward,
// Because replacement must correctly handle various URL-encoded/escaped variants, easy to miss.
func redactTransportError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		host := ""
		if u, parseErr := url.Parse(uerr.URL); parseErr == nil {
			host = u.Host
		}
		if uerr.Err != nil {
			return fmt.Sprintf("%s %s: %s", uerr.Op, host, uerr.Err)
		}
		return fmt.Sprintf("%s %s: unknown error", uerr.Op, host)
	}
	// Non-*url.Error (such as errors returned by the redirect policy) may also contain addresses; route them all through redaction.
	return redactURLsInText(err.Error())
}

// redactURLsInText replaces http(s) URLs appearing in a text with their redacted form.
//
// Used as a fallback for errors without structured fields (redirect policy errors, custom errors from third-party libraries).
// Only recognizes http/https prefixes, splitting on whitespace and quotes—addresses will not contain these two character types.
func redactURLsInText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
			end := len(rest)
			if j := strings.IndexAny(rest, " \t\n\"'"); j >= 0 {
				end = j
			}
			b.WriteString(redactRequestTarget(rest[:end]))
			i += end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
