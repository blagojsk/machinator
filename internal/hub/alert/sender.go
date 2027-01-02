package alert

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// Sender delivers one Payload to a channel of a fixed kind. There is exactly
// one implementation per model.ChannelKind, and Notifier picks the right one
// by looking the channel's Kind up in a map — never by a type switch on the
// Sender itself, so a new kind is a new case in that map and a new type here,
// nothing else.
type Sender interface {
	// Send delivers p to a channel configured with cfg — that channel's own
	// Config, secrets included, never a Redacted copy.
	Send(ctx context.Context, cfg map[string]string, p Payload) error
}

// postJSON is every JSON-webhook Sender's whole HTTP concern: marshal,
// POST, and turn a non-2xx response into a refusal naming its status. No
// error of it holds the URL, which is the channel's secret, or anything the
// receiver sent beyond that status.
func postJSON(ctx context.Context, client *http.Client, url string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("alert: encode payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Host == "" {
		// url.Parse quotes parts of what it rejects, so its own error is dropped.
		return model.Refused(errors.New("alert: the channel's URL is not valid"))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("alert: send request: %w", transportCause(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return model.Refused(fmt.Errorf("alert: the channel answered %d", resp.StatusCode))
	}
	return nil
}

// transportCause is what of a failed request's error may be logged. A *url.Error holds the URL, and some of what it
// wraps quotes the receiver's answer, so an error known to hold neither is passed on, and any other says why it is
// left out. A failed dial or lookup names the channel's host, which is no secret.
func transportCause(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr *net.OpError
	var certErr *tls.CertificateVerificationError
	switch {
	case errors.As(err, &netErr), errors.As(err, &certErr), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, context.Canceled), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, http.ErrSchemeMismatch):
		return err
	}
	return errors.New("the answer was not usable HTTP, or a redirect failed; " +
		"the cause is left out, as it may quote the URL")
}

// webhookSender posts the whole Payload as JSON to cfg["url"] — the shape
// every webhook channel has sent since before channels existed, kept as its
// own kind so a plain JSON destination (ntfy, a custom receiver) needs no
// translation.
type webhookSender struct {
	client *http.Client
}

func (s *webhookSender) Send(ctx context.Context, cfg map[string]string, p Payload) error {
	return postJSON(ctx, s.client, cfg["url"], p)
}

// slackSender posts {"text": ...} to cfg["webhook_url"], the shape a Slack
// incoming webhook renders without a translator. Blocks are the richer,
// optional half of that API; v1 sends the same line every other kind gets.
type slackSender struct {
	client *http.Client
}

func (s *slackSender) Send(ctx context.Context, cfg map[string]string, p Payload) error {
	return postJSON(ctx, s.client, cfg["webhook_url"], map[string]string{"text": p.Text})
}

// discordSender posts {"content": ...} to cfg["webhook_url"], Discord's own
// incoming-webhook shape.
type discordSender struct {
	client *http.Client
}

func (s *discordSender) Send(ctx context.Context, cfg map[string]string, p Payload) error {
	return postJSON(ctx, s.client, cfg["webhook_url"], map[string]string{"content": p.Text})
}

// telegramAPIBase is the real Telegram Bot API host. telegramSender keeps it
// as a field rather than a constant baked into Send so a test can point it
// at an httptest server instead.
const telegramAPIBase = "https://api.telegram.org"

// telegramSender calls the bot API's sendMessage with chat_id and text.
// parse_mode is left unset on purpose — "off" in the hub spec's own words —
// so a message containing Markdown or HTML metacharacters (a unit name, a URL)
// is never misread as formatting.
type telegramSender struct {
	client  *http.Client
	baseURL string
}

func (s *telegramSender) Send(ctx context.Context, cfg map[string]string, p Payload) error {
	url := s.baseURL + "/bot" + cfg["bot_token"] + "/sendMessage"
	return postJSON(ctx, s.client, url, map[string]string{"chat_id": cfg["chat_id"], "text": p.Text})
}

// smtpConfig is MACHINATOR_SMTP_URL, parsed once at startup: the server every
// email channel sends through, and the From address every one of them sends
// as. Only the recipient — cfg["to"] — is per-channel.
type smtpConfig struct {
	addr     string // host:port
	user     string
	pass     string
	from     string
	implicit bool // smtps://: TLS from the first byte, never STARTTLS
}

// parseSMTPURL reads smtp://user:pass@host:port?from=addr or its smtps://
// twin. The port is required rather than defaulted from the scheme: a typo'd
// host with no port is a misconfiguration worth refusing at startup, not a
// guess about which of 587 or 465 was meant.
//
// No error quotes the URL: with an unescaped password, any part of it may be
// the password. A path other than / is refused, since it is what an unescaped slash leaves.
func parseSMTPURL(raw string) (smtpConfig, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Path != "" && u.Path != "/") {
		return smtpConfig{}, errors.New(
			"alert: MACHINATOR_SMTP_URL is not a valid URL; a password with special characters must be percent-encoded")
	}
	var cfg smtpConfig
	switch u.Scheme {
	case "smtp":
	case "smtps":
		cfg.implicit = true
	default:
		return smtpConfig{}, errors.New("alert: MACHINATOR_SMTP_URL scheme must be smtp or smtps")
	}
	if host, port, err := net.SplitHostPort(u.Host); err != nil || host == "" || port == "" {
		return smtpConfig{}, errors.New(
			"alert: MACHINATOR_SMTP_URL needs a host and a port; " +
				"a password with special characters must be percent-encoded")
	}
	cfg.addr = u.Host
	if u.User != nil {
		cfg.user = u.User.Username()
		cfg.pass, _ = u.User.Password()
	}
	cfg.from = u.Query().Get("from")
	if cfg.from == "" {
		return smtpConfig{}, errors.New("alert: MACHINATOR_SMTP_URL needs a from query parameter")
	}
	return cfg, nil
}

// Mailer sends one plain-text email through the hub's own SMTP settings. With a user, an smtp:// URL requires
// STARTTLS and then AUTH, and the delivery fails before MAIL FROM when the server offers either less: the
// password is never sent in clear and a message meant to be authenticated never goes unauthenticated. Without a
// user, STARTTLS is used when the server offers it and never required: a relay reachable only on a private
// network the operator already trusts is a legitimate MACHINATOR_SMTP_URL. smtps:// is TLS from the first byte.
type Mailer struct {
	smtp smtpConfig
	// tls is the base of every TLS handshake; only a test sets it, to trust its own certificate.
	tls *tls.Config
}

// NewMailer builds the Mailer for MACHINATOR_SMTP_URL, refusing a URL parseSMTPURL refuses.
func NewMailer(smtpURL string) (*Mailer, error) {
	cfg, err := parseSMTPURL(smtpURL)
	if err != nil {
		return nil, err
	}
	return &Mailer{smtp: cfg}, nil
}

func (m *Mailer) tlsConfig(host string) *tls.Config {
	cfg := &tls.Config{}
	if m.tls != nil {
		cfg = m.tls.Clone()
	}
	cfg.ServerName = host
	return cfg
}

// Send delivers body to the address to under subject, from the URL's from address. A to or a subject holding a
// CR or an LF is refused before any connection: a header value with a line break would add a header.
func (m *Mailer) Send(ctx context.Context, to, subject, body string) error {
	if strings.ContainsAny(to, "\r\n") || strings.ContainsAny(subject, "\r\n") {
		return model.Refused(errors.New("alert: email header holds a line break"))
	}
	host, _, err := net.SplitHostPort(m.smtp.addr)
	if err != nil {
		return fmt.Errorf("alert: smtp address %q: %w", m.smtp.addr, err)
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", m.smtp.addr)
	if err != nil {
		return fmt.Errorf("alert: dial %s: %w", m.smtp.addr, err)
	}
	if m.smtp.implicit {
		conn = tls.Client(conn, m.tlsConfig(host))
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("alert: smtp handshake with %s: %w", m.smtp.addr, err)
	}
	defer c.Close()

	if !m.smtp.implicit {
		offered, _ := c.Extension("STARTTLS")
		if !offered && m.smtp.user != "" {
			return fmt.Errorf("alert: smtp server at %s offers no STARTTLS", m.smtp.addr)
		}
		if offered {
			if err := c.StartTLS(m.tlsConfig(host)); err != nil {
				return fmt.Errorf("alert: starttls with %s: %w", m.smtp.addr, err)
			}
		}
	}
	if m.smtp.user != "" {
		offered, _ := c.Extension("AUTH")
		if !offered && !m.smtp.implicit {
			return fmt.Errorf("alert: smtp server at %s offers no AUTH", m.smtp.addr)
		}
		if offered {
			if err := c.Auth(smtp.PlainAuth("", m.smtp.user, m.smtp.pass, host)); err != nil {
				return fmt.Errorf("alert: smtp auth: %w", err)
			}
		}
	}
	if err := c.Mail(m.smtp.from); err != nil {
		return fmt.Errorf("alert: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) {
			return model.Refused(fmt.Errorf("alert: the mail server refused the recipient: %d", reply.Code))
		}
		return fmt.Errorf("alert: RCPT TO %s: %w", to, err)
	}
	wc, err := c.Data()
	if err != nil {
		return fmt.Errorf("alert: DATA: %w", err)
	}
	if _, err := wc.Write(emailBody(m.smtp.from, to, subject, body)); err != nil {
		_ = wc.Close()
		return fmt.Errorf("alert: write message: %w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("alert: close message: %w", err)
	}
	return c.Quit()
}

// emailSender sends p as a plain-text email to cfg["to"] through its Mailer.
type emailSender struct {
	mailer *Mailer
}

func (s *emailSender) Send(ctx context.Context, cfg map[string]string, p Payload) error {
	to := cfg["to"]
	if to == "" {
		return model.Refused(errors.New(`alert: email channel config has no "to" address`))
	}
	return s.mailer.Send(ctx, to, p.Title, p.Text)
}

// emailBody is the smallest RFC 5322 message a mail server will accept: the
// three headers a client needs to show something sensible, a blank line,
// and the text.
func emailBody(from, to, subject, text string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	fmt.Fprintf(&b, "\r\n%s\r\n", text)
	return b.Bytes()
}
