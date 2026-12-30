package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"
)

// dingTalkChannel implements the DingTalk custom robot.
//
// Platform characteristics (which determine the implementation trade-offs here):
//   - Per-bot rate limit is 20 messages/minute; excess sends are silently dropped (HTTP may still be 200),
//     So rate limiting must be done on the client side, see DefaultRatePerMin.
//   - Security setting: pick one of three: signing / custom keyword / IP whitelist. Signing is the only one that does not depend on
//     the message content scheme, so only signing is supported (also supports a bare webhook with all three disabled).
//   - Both success and failure return HTTP 200, distinguished by errcode in the body — do not check errcode
//     Will record delivery failures as successes.
type dingTalkChannel struct{}

func (dingTalkChannel) Kind() string { return KindDingTalk }

func (dingTalkChannel) DefaultRatePerMin() int { return 20 }

// The DingTalk Webhook URL contains access_token and is itself a credential, so it is masked in full.
func (dingTalkChannel) SecretKeys() []string { return []string{"webhook", "secret"} }

// The target is the DingTalk Webhook address itself; changing the address must also re-specify the signing secret for the new address.
func (dingTalkChannel) DestinationKeys() []string { return []string{"webhook"} }

func (dingTalkChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Webhook URL is required")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("Invalid Webhook URL: %w", err)
	}
	return nil
}

// Send delivers one message. When there is a callback link and it is a single item, use ActionCard (with button); otherwise use markdown.
func (c dingTalkChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	hook := cfgString(cfg, "webhook")
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	endpoint, err := dingTalkSignedURL(hook, cfgString(cfg, "secret"), time.Now())
	if err != nil {
		return 0, Permanent(err)
	}

	title := markdownTitle(m)
	// DingTalk markdown body has no explicit byte limit, but a limit is still enforced to prevent evidence fields from expanding abnormally.
	text, kept := markdownBody(m, 20000)

	var payload any
	if !m.Batch && len(m.Items) == 1 && m.Items[0].DetailURL != "" {
		payload = map[string]any{
			"msgtype": "actionCard",
			"actionCard": map[string]any{
				"title":          title,
				"text":           text,
				"btnOrientation": "0",
				"singleTitle":    "View details",
				"singleURL":      m.Items[0].DetailURL,
			},
		}
	} else {
		payload = map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]any{"title": title, "text": text},
		}
	}

	raw, err := doJSON(ctx, "POST", endpoint, nil, payload)
	if err != nil {
		return 0, err
	}
	// DingTalk hides business errors inside 200 responses.
	var res struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("Failed to parse DingTalk response: %w (%s)", err, snippet(raw))
	}
	if res.ErrCode != 0 {
		// 301000 is a signature verification failure, 310000 is a keyword mismatch—both are configuration errors,
		// Retries will not self-heal.
		return 0, Permanent(fmt.Errorf("DingTalk returned error %d: %s", res.ErrCode, res.ErrMsg))
	}
	return kept, nil
}

// dingTalkSignedURL appends timestamp and sign parameters to the webhook per the official signing rules.
//
// Rule: string to sign = timestamp + "\n" + secret, the HMAC-SHA256 **key is also secret**,
// Base64-encode the result, then URL-encode it. timestamp is in milliseconds. Return as-is when secret is empty,
// to support bots without signing enabled.
func dingTalkSignedURL(hook, secret string, now time.Time) (string, error) {
	if secret == "" {
		return hook, nil
	}
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	u, err := url.Parse(hook)
	if err != nil {
		// Do not pass through err: the error text from url.Parse contains the full address (including access_token).
		return "", fmt.Errorf("Failed to parse Webhook address: %s", redactRequestTarget(hook))
	}
	q := u.Query()
	q.Set("timestamp", ts)
	q.Set("sign", sign)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// validateHTTPURL checks that the address is usable and the scheme is supported, and performs an internal-network check for literal IP targets.
//
// Two points to note:
//
//  1. **Error messages must be redacted**. url.Parse itself returns *url.Error, whose Error() includes
//     **the full raw URL**, while for these providers in this feature the URL itself embeds credentials (DingTalk access_token,
//     WeCom key, Telegram bot token, Feishu hook id). Previously this directly did `return err`,
//     So the "invalid address format" error leaked the credentials out, flowing into the test endpoint's 400 response,
//     The last_error persisted for each delivery, server logs, and the delivery history API.
//
//  2. **Literal IPs are directly judged as internal**, domains are left for the dialing stage to judge (blockInternalDial is the final
//     an effective point, and can also cover DNS rebinding). Doing it once here is so that a prompt can be obtained when saving the config,
//     rather than waiting until the first delivery fails.
//
// The protocol restriction is defensive: file:///gopher:// and similar can cause http.Client to produce unexpected
// behavior (already blocked by the scheme check, but there is no reason to open up this surface).
func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("Unable to resolve address (%s)", redactRequestTarget(raw))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("Only http/https is supported, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("Hostname is required")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isBlockedDialIP(ip) && !allowLocalTargets() {
		return fmt.Errorf("Refusing to deliver to localhost/link-local address %s (if you really need to deliver to a local service, set %s=1)", ip, AllowLocalTargetsEnv)
	}
	return nil
}
