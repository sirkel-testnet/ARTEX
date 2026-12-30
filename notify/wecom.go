package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// weComMarkdownLimit is the hard cap for WeCom group bot markdown content (bytes, not characters).
// This is the tightest limit among all six channels, and the main reason TruncateBytes exists.
const weComMarkdownLimit = 4096

// weComChannel implements the WeCom group bot.
//
// Platform characteristics:
//   - Authentication is only via the key in the URL; signing is not supported—so the webhook address itself is the entire credential.
//   - markdown content limit is 4096 **bytes**; if too long the whole entry is rejected (not truncated). Chinese is 3 bytes/char,
//     This means only a little over 1,000 characters can be written in the body, so client-side truncation is required.
//   - Rate limit: 20 requests/minute, also covered by client-side rate limiting.
type weComChannel struct{}

func (weComChannel) Kind() string { return KindWeCom }

func (weComChannel) DefaultRatePerMin() int { return 20 }

// WeCom has only one credential, the Webhook (the key in the URL), and it does not support signing —
// The entire address is the full credential; no other fields need masking.
func (weComChannel) SecretKeys() []string { return []string{"webhook"} }

// WeCom has only one Webhook field, which is both the destination and the credential, so there is no such thing as "credentials left over after changing the address".
func (weComChannel) DestinationKeys() []string { return []string{"webhook"} }

func (weComChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Webhook URL is required")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("Invalid Webhook URL: %w", err)
	}
	return nil
}

func (c weComChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	// The summary batch can be long (50 entries × one line each + prefix), easily exceeding 4096 bytes.
	// Truncation is done here rather than relying on platform errors: rejection means the whole batch is lost, while truncation at least delivers the first few entries.
	content, kept := markdownBody(m, weComMarkdownLimit)
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]any{"content": content},
	}
	raw, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("Failed to parse WeCom response: %w (%s)", err, snippet(raw))
	}
	if res.ErrCode != 0 {
		// 45009 means API call limit exceeded—the platform's rate-limit window rolls, so retrying after backoff is effective,
		// So it is explicitly classified as retryable. Reaching here means the client's rate_per_min is configured too aggressively,
		// Retries are only a fallback; the real fix is to lower the rate limit value for this channel.
		if res.ErrCode == 45009 {
			return 0, fmt.Errorf("WeCom rate limited (%d): %s", res.ErrCode, res.ErrMsg)
		}
		// 93000 means the webhook key is invalid—a permanent failure; retries will not self-heal.
		return 0, Permanent(fmt.Errorf("WeCom returned error %d: %s", res.ErrCode, res.ErrMsg))
	}
	return kept, nil
}
