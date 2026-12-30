package notify

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// emailDialTimeout / emailSessionTimeout respectively constrain connection establishment and the entire SMTP session.
// net/smtp itself has no timeout mechanism; without these two, a stuck peer will
// The delivery goroutine hangs there forever — while the dispatcher is single-goroutine serial processing,
// equivalent to the entire notification system being down.
const (
	emailDialTimeout    = 10 * time.Second
	emailSessionTimeout = 45 * time.Second
)

// emailChannel implements SMTP email delivery.
type emailChannel struct{}

func (emailChannel) Kind() string { return KindEmail }

// Email has no platform rate limit, but it should not be used to spam; provide a lenient default.
func (emailChannel) DefaultRatePerMin() int { return 60 }

// Only mask the password. The SMTP host, account, and recipients are not secrets; masking them only makes editing more troublesome.
func (emailChannel) SecretKeys() []string { return []string{"password"} }

// host/port determines which server the password is handed to; tls determines whether transmission is encrypted. Any change in any of the three
// Require re-entering the password — and make the 'disable TLS' step explicitly include credentials, not just a casual change.
func (emailChannel) DestinationKeys() []string { return []string{"host", "port", "tls"} }

func (emailChannel) Validate(cfg map[string]any) error {
	if cfgString(cfg, "host") == "" {
		return errors.New("SMTP server address is required")
	}
	port := cfgInt(cfg, "port")
	if port <= 0 || port > 65535 {
		return errors.New("Invalid SMTP port (must be 1-65535)")
	}
	if cfgString(cfg, "from") == "" {
		return errors.New("Sender address is required")
	}
	if len(cfgStrings(cfg, "to")) == 0 {
		return errors.New("At least one recipient address is required")
	}
	return nil
}

func (c emailChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	host := cfgString(cfg, "host")
	port := cfgInt(cfg, "port")
	from := cfgString(cfg, "from")
	to := cfgStrings(cfg, "to")
	username := cfgString(cfg, "username")
	password := cfgString(cfg, "password")
	implicitTLS := cfgBool(cfg, "tls")

	msg, err := buildEmailMessage(from, to, m)
	if err != nil {
		return 0, Permanent(err)
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	client, err := emailDial(ctx, addr, host, implicitTLS)
	if err != nil {
		return 0, err
	}
	defer client.Close()

	// STARTTLS: upgrade if the peer supports it. Credentials must not be sent over a plaintext session (see the auth note below).
	if !implicitTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				return 0, fmt.Errorf("STARTTLS failed: %w", err)
			}
		}
	}
	if username != "" {
		if err := client.Auth(smtp.PlainAuth("", username, password, host)); err != nil {
			// smtp.PlainAuth will refuse to send credentials over an unencrypted connection (unless the target is localhost).
			// This is **correct** security behavior and must not be bypassed, but the reason needs to be translated clearly—
			// Otherwise users will only see "unencrypted connection" and not know what to do.
			if strings.Contains(err.Error(), "unencrypted connection") {
				return 0, Permanent(fmt.Errorf("Refusing to send credentials: connection is not encrypted. Please enable TLS, or switch to port 465 (implicit TLS), or check \"Enable TLS\" (%w)", err))
			}
			return 0, Permanent(fmt.Errorf("SMTP authentication failed: %w", err))
		}
	}
	if err := client.Mail(from); err != nil {
		return 0, smtpStageError(fmt.Sprintf("Sender %s was rejected", from), err)
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return 0, smtpStageError(fmt.Sprintf("Recipient %s was rejected", rcpt), err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return 0, fmt.Errorf("SMTP DATA failed: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return 0, fmt.Errorf("Failed to write email body: %w", err)
	}
	if err := w.Close(); err != nil {
		return 0, fmt.Errorf("Failed to submit email: %w", err)
	}
	// A failed Quit does not affect the fact that "the email has been accepted by the server"; therefore its error is ignored.
	_ = client.Quit()
	// Emails are not length-truncated (the entire HTML body is sent), and the whole batch counts as delivered.
	return len(m.Items), nil
}

// emailDial establishes an SMTP connection.
//
// implicitTLS=true uses the 465-style "TLS on connect" path; false connects in plaintext on 25/587 then
// STARTTLS. The two cannot be mixed: sending a plaintext greeting to port 465 will be disconnected immediately.
//
// Set the session deadline at **connection establishment** (not afterward), because net/smtp's Client takes the underlying
// The connection is hidden in an unexported field, so external code cannot get it; once the connection is handed out, it can only rely on a pre-set deadline
// Fallback. This also covers blocking during the handshake phase.
// Control attaches blockInternalDial, sharing the same guard as HTTP-based channels. Without it, SMTP
// is exactly the gap in the entire SSRF protection: setting host to 169.254.169.254 or 127.0.0.1 allows a direct connection,
// And when the smtp.NewClient handshake fails, it wraps the line returned by the peer into the error, which via last_error
// is echoed back by the delivery history API, forming a semi-blind read primitive; the timing difference between "connection refused vs timeout" can also
// Used to probe ports. The dial stage is the final enforcement point and also covers DNS rebinding.
func emailDial(ctx context.Context, addr, host string, implicitTLS bool) (*smtp.Client, error) {
	d := &net.Dialer{Timeout: emailDialTimeout, Control: blockInternalDial}
	var conn net.Conn
	var err error
	if implicitTLS {
		conn, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("Failed to connect to SMTP server: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(emailSessionTimeout))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("SMTP handshake failed: %w", err)
	}
	return client, nil
}

// smtpStageError classifies a stage failure as "retryable" or "permanent" based on the SMTP reply code.
//
// Why this must be distinguished: SMTP 4xx and 5xx have completely different semantics—
//   - 4xx (450 greylist, 451 local error, 452 insufficient storage) are **temporary** rejections,
//     The standard practice is to retry later; greylisting in particular is encountered on almost every first delivery attempt.
//   - 5xx (550 user does not exist, 553 invalid address) is a permanent rejection, retrying is pointless.
//
// If all are treated as permanent failures, a mail server with graylisting enabled will cause **every** push to fail on the first attempt
// After attempts it falls into failed—and this kind of failure is exactly where automatic retry should play its biggest role.
// The response code is taken from the first three digits of the error text; if no code is available, treat it as retryable (better to try once more,
// Also, don't treat a possible transient failure as fatal just because it can't be parsed).
func smtpStageError(what string, err error) error {
	code := smtpReplyCode(err.Error())
	if code >= 500 && code < 600 {
		return Permanent(fmt.Errorf("%s: %w", what, err))
	}
	return fmt.Errorf("%s: %w", what, err)
}

// smtpReplyCode extracts the leading three-digit reply code from the SMTP error text, returning 0 if not found.
// net/smtp does not export error code fields, so they can only be extracted from the text; the format is "450 4.7.1 ...".
func smtpReplyCode(text string) int {
	if len(text) < 3 {
		return 0
	}
	n, err := strconv.Atoi(text[:3])
	if err != nil {
		return 0
	}
	return n
}

// buildEmailMessage assembles a complete RFC 5322 email.
//
// The body is base64-encoded for two reasons: first, SMTP requires a single line to be no more than 1000 bytes, while HTML
// Body text (especially summary emails) easily has overly long lines; second, base64 naturally never has lines starting with "."
// line, avoiding the hassle of SMTP dot escaping.
func buildEmailMessage(from string, to []string, m Message) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	// Chinese subjects must be RFC 2047 encoded, otherwise clients will display them as garbled text.
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", htmlTitle(m)))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	// Email has no hard length limit, so the body is not truncated.
	b.WriteString("\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(htmlBody(m, 0)))
	// base64 wraps at 76 characters, conforming to RFC 2045.
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded + "\r\n")
	return b.String(), nil
}
