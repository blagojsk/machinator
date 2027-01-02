package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// errDial stands for any failure whose text names something a member must not read.
var errDial = errors.New("dial tcp 10.0.0.1:443: refused")

func logTo(logs *syncBuffer) func(*Config) {
	return func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) }
}

func TestStoredText(t *testing.T) {
	const cause = "10.0.0.1"
	const fixed = "the step failed; the hub's log has the cause"
	tests := []struct {
		name string
		err  error
		want string // "" means err's own text, and nothing logged
	}{
		{"a refusal", model.Refused(errors.New("name a host")), ""},
		{"an outage", &tunnel.Error{Provider: "cloudflare", Status: 503, Message: "down"}, ""},
		{"not found", fmt.Errorf("host %q: %w", "web", store.ErrNotFound), ""},
		{"no hosts in the store", store.ErrNoHosts, ""},
		{"unreachable", fmt.Errorf("%w: web is not reporting", ErrHostUnreachable), ""},
		{"timeout", ErrCommandTimeout, ""},
		{"no hosts", ErrNoHosts, ""},
		{"nothing to roll back to", ErrNothingToRollBackTo, ""},
		{"no online host", ErrNoOnlineHost, ""},
		{"forbidden", ErrForbidden, ""},
		{"disabled", ErrOrganizationDisabled, ""},
		{"restore in flight", ErrRestoreInFlight, ""},
		{"database removing", ErrDatabaseRemoving, ""},
		{"database creating", ErrDatabaseCreating, ""},
		{"stack re-applying", ErrStackReapplying, ""},
		{"a refused app key", model.Refused(fmt.Errorf("%w: the private key is not PEM", ErrGitHubApp)), ""},
		{"no key", store.ErrNoSecretsKey, "no secrets key configured"},
		{"decrypt", fmt.Errorf("%w: %v", store.ErrDecrypt, errDial), "could not decrypt a stored value"},
		{"github", fmt.Errorf("%w: %w", ErrGitHubApp, errDial),
			"github app: github could not be reached or its answer could not be read"},
		{"anything else", fmt.Errorf("store: read: %w", errDial), fixed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := &syncBuffer{}
			s := &Service{log: slog.New(slog.NewTextHandler(logs, nil))}
			want := tc.want
			if want == "" {
				want = tc.err.Error()
			}
			if got := s.storedText(tc.err, "the step", "run", "r1"); got != want {
				t.Errorf("storedText = %q, want %q", got, want)
			}
			logged := logs.String()
			switch {
			case tc.want == "" && logged != "":
				t.Errorf("logged %q, want nothing", logged)
			case tc.want != "" && (!strings.Contains(logged, "level=ERROR") || !strings.Contains(logged, "run=r1") ||
				strings.Contains(tc.err.Error(), cause) && !strings.Contains(logged, cause)):
				t.Errorf("logged %q, want an error with the cause and the row", logged)
			}
		})
	}
}

// telegramTo sends what is meant for the bot API to a test server instead.
type telegramTo struct{ base string }

func (t telegramTo) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.telegram.org" {
		to, err := url.Parse(t.base)
		if err != nil {
			return nil, err
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = to.Scheme, to.Host
	}
	return http.DefaultTransport.RoundTrip(r)
}

// refusedAddress is an address nothing listens on.
func refusedAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return addr
}

func TestAFailedDeliveryHoldsNoChannelSecret(t *testing.T) {
	ctx := context.Background()
	const path, token = "PATHSECRET", "TOKENSECRET"
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no hook at "+r.URL.Path, http.StatusNotFound)
	}))
	t.Cleanup(echo.Close)
	garbled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "garbled"+r.URL.Path+"\r\n\r\n")
	}))
	t.Cleanup(garbled.Close)
	down := "http://" + refusedAddress(t)
	relay := refusedAddress(t)

	const fixed = "the delivery failed; the hub's log has the cause"
	hook := func(key, base string) map[string]string { return map[string]string{key: base + "/hooks/" + path} }
	bot := map[string]string{"bot_token": token, "chat_id": "1"}
	mail := map[string]string{"to": "ops@example.com"}
	answered := "alert: the channel answered 404"
	tests := []struct {
		name     string
		kind     model.ChannelKind
		config   map[string]string
		telegram string
		smtp     string
		want     string
		logged   string
	}{
		{"webhook answers 404", model.ChannelWebhook, hook("url", echo.URL), "", "", answered, "404"},
		{"slack answers 404", model.ChannelSlack, hook("webhook_url", echo.URL), "", "", answered, "404"},
		{"discord answers 404", model.ChannelDiscord, hook("webhook_url", echo.URL), "", "", answered, "404"},
		{"telegram answers 404", model.ChannelTelegram, bot, echo.URL, "", answered, "404"},
		{"webhook refused", model.ChannelWebhook, hook("url", down), "", "", fixed, "connection refused"},
		{"slack refused", model.ChannelSlack, hook("webhook_url", down), "", "", fixed, "connection refused"},
		{"discord refused", model.ChannelDiscord, hook("webhook_url", down), "", "", fixed, "connection refused"},
		{"telegram refused", model.ChannelTelegram, bot, down, "", fixed, "connection refused"},
		{"a garbled answer", model.ChannelWebhook, hook("url", garbled.URL), "", "", fixed, "may quote the URL"},
		{"TLS spoken to a plain server", model.ChannelWebhook,
			hook("url", "https://"+strings.TrimPrefix(garbled.URL, "http://")), "", "", fixed, "HTTP response to HTTPS client"},
		{"a URL with no scheme", model.ChannelSlack, hook("webhook_url", "hooks.example.com"), "", "",
			"alert: the channel's URL is not valid", "not valid"},
		{"a URL with no host", model.ChannelWebhook, hook("url", "https://"), "", "",
			"alert: the channel's URL is not valid", "not valid"},
		{"a URL that does not parse", model.ChannelWebhook,
			map[string]string{"url": "http://127.0.0.1:" + path + "/x"}, "", "",
			"alert: the channel's URL is not valid", "not valid"},
		{"the relay is down", model.ChannelEmail, mail, "", "smtp://" + relay + "?from=a@example.com", fixed, relay},
		{"no sender", model.ChannelEmail, mail, "", "",
			`alert: no sender configured for channel kind "email"`, "no sender configured"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := &syncBuffer{}
			f := newFixture(t, logTo(logs))
			notifier, err := alert.New(f.st, alert.Config{
				SMTPURL:    tc.smtp,
				HTTPClient: &http.Client{Transport: telegramTo{tc.telegram}, Timeout: 5 * time.Second},
				Logger:     slog.New(slog.NewTextHandler(logs, nil)),
			})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			f.handler = notifier
			ch, err := f.org.AddChannel(ctx,
				model.Channel{Name: "ops", Kind: tc.kind, Config: tc.config, Enabled: true})
			if err != nil {
				t.Fatalf("AddChannel: %v", err)
			}
			if _, err := f.org.AddRoute(ctx, model.Route{ChannelID: ch.ID, MinSeverity: model.Warning}); err != nil {
				t.Fatalf("AddRoute: %v", err)
			}

			res, err := f.TestChannel(ctx, f.principal("claude"), ch.ID)
			if err != nil {
				t.Fatalf("TestChannel: %v", err)
			}
			if err := notifier.Handle(ctx, f.orgID, model.Event{
				Kind: model.EventUnitFailed, Subject: "nginx.service", Severity: model.Critical,
			}); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			events := eventsOfKind(t, f, model.EventNotificationFailed)
			if len(events) != 1 {
				t.Fatalf("events = %+v, want one notification_failed", events)
			}
			for where, text := range map[string]string{"event": events[0].Message, "test result": res.Error} {
				if text != tc.want {
					t.Errorf("%s = %q, want %q", where, text, tc.want)
				}
			}
			logged := logs.String()
			if strings.Contains(logged, path) || strings.Contains(logged, token) {
				t.Errorf("the log holds the channel's secret: %s", logged)
			}
			if !strings.Contains(logged, tc.logged) {
				t.Errorf("the log lacks %q: %s", tc.logged, logged)
			}
		})
	}
}
