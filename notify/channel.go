package notify

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// Channel adapts a notification channel. The implementation must be **stateless**: the same instance will be used by multiple channels
// Config is reused concurrently; credentials are always passed in via the cfg parameter.
type Channel interface {
	// Kind returns the channel type identifier, which must match the registry key.
	Kind() string
	// Validate is called when saving the configuration, validating required fields and format. The returned error will be displayed directly to
	// configurer, so the message should state 'which field is missing' rather than a generic 'invalid configuration'.
	Validate(cfg map[string]any) error
	// Send delivers a message once, returning the **number of items actually delivered** and an error.
	//
	// Why return the count: every platform has a message length limit; when the summary message cannot fit the whole batch, it will be truncated.
	// If the caller unconditionally marks the entire batch as delivered, the truncated entries disappear—not visible in the message,
	// Delivery history also shows success, and nowhere can you discover that the vulnerability was never sent. After returning kept,
	// Caller only marks the first kept entries; the rest are left for the next batch.
	//
	// Returning an error indicates delivery failure, where *PermanentError means it should not be retried.
	// On failure, kept is meaningless; callers should ignore it.
	Send(ctx context.Context, cfg map[string]any, m Message) (int, error)
	// DefaultRatePerMin returns the channel's officially recommended per-minute delivery limit, used as the default when creating a channel instance
	// default rate limit value when applicable. Returning 0 means no known limit.
	DefaultRatePerMin() int
	// SecretKeys returns the credential key names in the channel configuration. When echoed by the API, the values of these keys are masked,
	// If a masked value is received on update, keep the original value in the DB. Only the implementation itself knows which fields count as credentials
	// (For WeCom, the entire Webhook URL is the credential, whereas for DingTalk it is only the secret within it),
	// So this knowledge must be provided by the channel, not guessed by the upper layer.
	SecretKeys() []string
	// DestinationKeys returns the key names in this channel's config that determine "where messages go."
	//
	// Like SecretKeys, these are security-related things: the target address and credentials are two independent sets of fields,
	// If "change only the address and keep credentials as-is" were allowed, anyone who can modify channel configuration could obtain the real credentials in the database
	// If sent to a server you control, the mask configured on the channel becomes completely meaningless.
	// See PrepareConfigUpdate for details.
	DestinationKeys() []string
}

// registry is the channel registry. Deliberately uses an explicit literal instead of init() self-registration: this way "which channels exist"
// You can see everything in one place, and adding a channel exposes omissions at compile time rather than relying on runtime side effects.
var registry = map[string]Channel{
	KindDingTalk: dingTalkChannel{},
	KindFeishu:   feishuChannel{},
	KindWeCom:    weComChannel{},
	KindWebhook:  webhookChannel{},
	KindTelegram: telegramChannel{},
	KindEmail:    emailChannel{},
}

// Get returns the channel implementation for the given kind.
func Get(kind string) (Channel, bool) {
	c, ok := registry[kind]
	return c, ok
}

// ValidKind reports whether kind is a supported channel type.
func ValidKind(kind string) bool {
	_, ok := registry[kind]
	return ok
}

// Kinds returns all supported channel types, sorted lexicographically (for stable display in the UI dropdown).
func Kinds() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PermanentError marks a delivery failure that should not be retried: credential errors, target rejection, invalid request body, etc.
// Retries only make sense for transient failures (network jitter, rate limiting, peer 5xx); repeatedly backing off and retrying permanent failures
// It will neither succeed nor will it drown the real error in retry logs.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent marks err as a permanent failure. When err is nil, it returns nil,
// Convenient to write as `return Permanent(someCheck())`.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsPermanent reports whether the err chain carries a permanent failure marker.
func IsPermanent(err error) bool {
	var pe *PermanentError
	return errors.As(err, &pe)
}

// ---- Config reading helper ----
//
// Channel configuration comes from a JSONB column in the database and, after deserialization via encoding/json, is a map[string]any,
// Numbers are always float64 and arrays are []any. The helpers below unify this conversion and tolerate user
// Type mismatch caused by leaving it blank in the UI (e.g. entering the port as a string).

// cfgString gets a string config item and always trims leading/trailing whitespace—copy-pasting from web forms easily includes it.
func cfgString(cfg map[string]any, key string) string {
	v, ok := cfg[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// cfgInt gets an integer config item, compatible with both float64 (JSON default) and string sources.
func cfgInt(cfg map[string]any, key string) int {
	switch v := cfg[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// cfgBool gets a boolean config item, compatible with strings "true"/"1".
func cfgBool(cfg map[string]any, key string) bool {
	switch v := cfg[key].(type) {
	case bool:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

// cfgStrings gets a string array config item, automatically trimming whitespace and dropping empty strings.
func cfgStrings(cfg map[string]any, key string) []string {
	raw, ok := cfg[key].([]any)
	if !ok {
		// Also accepts a single string, convenient for form submission when there is only one value.
		if s := cfgString(cfg, key); s != "" {
			return []string{s}
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cfgMap gets a string-map config item (such as custom HTTP headers), trims whitespace from keys and values, and drops empty keys.
func cfgMap(cfg map[string]any, key string) map[string]string {
	raw, ok := cfg[key].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		s, ok := v.(string)
		if !ok {
			continue
		}
		out[k] = s
	}
	return out
}
