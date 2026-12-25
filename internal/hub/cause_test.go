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
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// errDial stands for any failure whose text names something a member must not read.
var errDial = errors.New("dial tcp 10.0.0.1:443: refused")

func logTo(logs *syncBuffer) func(*Config) {
	return func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) }
}

// withoutCause asserts that a stored text is the fixed words and that the log has what it leaves out.
func withoutCause(t *testing.T, text, what, cause string, logs *syncBuffer) {
	t.Helper()
	if want := what + " failed; the hub's log has the cause"; !strings.Contains(text, want) {
		t.Errorf("stored %q, want %q", text, want)
	}
	if strings.Contains(text, cause) {
		t.Errorf("stored %q, which holds the cause %q", text, cause)
	}
	if !strings.Contains(logs.String(), cause) {
		t.Errorf("the log lacks the cause %q: %s", cause, logs.String())
	}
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

// causeDeployFixture is a deploy fixture whose log a test reads.
func causeDeployFixture(t *testing.T) (*deployFixture, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	f := newDeployFixture(t)
	f.log = slog.New(slog.NewTextHandler(logs, nil))
	return f, logs
}

func failedDeployLog(t *testing.T, f *deployFixture) string {
	t.Helper()
	rows := f.settled(t, 1)
	one, err := f.Deployment(context.Background(), f.actor, rows[0].ID)
	if err != nil {
		t.Fatalf("Deployment: %v", err)
	}
	if one.Status != model.DeploymentFailed {
		t.Fatalf("status = %q, want failed", one.Status)
	}
	return one.Log
}

func TestADeployLogKeepsTheCauseOut(t *testing.T) {
	f, logs := causeDeployFixture(t)
	storetest.Exec(t, f.st, `ALTER TABLE variables RENAME COLUMN value_ciphertext TO value_gone`)
	if _, err := f.Deploy(context.Background(), f.actor, f.app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	withoutCause(t, failedDeployLog(t, f), "the deploy", "value_ciphertext", logs)
}

func TestAPreviewDeployLogKeepsTheCauseOut(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	event := f.pullRequestEvent(5, "open", "five", sha("5"), "acme/shop", "main")
	if _, err := f.hook(t, "pull_request", event); err != nil {
		t.Fatalf("hook: %v", err)
	}
	pv := f.previews(t)[0]
	first := f.settledPreview(t, pv, 1)[0]
	f.quiesce()
	logs := &syncBuffer{}
	f.log = slog.New(slog.NewTextHandler(logs, nil))
	storetest.Exec(t, f.st, `ALTER TABLE previews RENAME COLUMN removal_reason TO reason_gone`)
	_, _, err := f.deployCommand(ctx, f.org, first)
	if err == nil {
		t.Fatal("deployCommand = nil, want the failed read")
	}
	withoutCause(t, f.storedText(err, "the deploy"), "the deploy", "removal_reason", logs)
}

func TestADatabaseThatCannotBeBroughtUpKeepsTheCauseOut(t *testing.T) {
	f := newDBFixture(t)
	logs := &syncBuffer{}
	f.log = slog.New(slog.NewTextHandler(logs, nil))
	f.startDatabase(context.Background(), model.Database{ID: "0badf00d", OrgID: f.orgID, HostID: f.host.ID,
		Name: "app", Engine: "oddity"}, "shop", "production", f.host, "secret")
	withoutCause(t, f.waitForEvent(t, "app", "could not be brought up").Message, "the database",
		"no compose file for the engine", logs)
}

func TestADeployLogStillSaysWhyNoImageWasRecorded(t *testing.T) {
	f, _ := causeDeployFixture(t)
	builder := f.online(t, "builder")
	storetest.Exec(t, f.st, `UPDATE applications SET build_host_id = $1 WHERE id = $2`, builder.ID, f.app.ID)
	if _, err := f.org.AddDeployments(context.Background(), model.Deployment{
		ApplicationID: f.app.ID, Kind: model.DeployKind,
	}, []string{f.host.ID}); err != nil {
		t.Fatalf("QueueDeployments: %v", err)
	}
	f.dispatchDeployments(context.Background())
	if log := failedDeployLog(t, f); !strings.Contains(log, "records no image for storefront") {
		t.Errorf("log = %q", log)
	}
}

func TestABackupLogKeepsTheCauseOut(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	logs := &syncBuffer{}
	f.log = slog.New(slog.NewTextHandler(logs, nil))
	fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")
	storetest.Exec(t, f.st, `ALTER TABLE storage_targets RENAME COLUMN secret_ciphertext TO secret_gone`)

	row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	done := f.settledBackup(t, row.ID)
	full, err := f.org.BackupByID(ctx, done.ID)
	if err != nil {
		t.Fatalf("BackupByID: %v", err)
	}
	withoutCause(t, full.Log, "the backup", "secret_ciphertext", logs)
}

// tunnelFailure is the newest tunnel_failed event's message, once there are want of them.
func tunnelFailure(t *testing.T, f *deployFixture, want int) string {
	t.Helper()
	return waitForEvents(t, f, model.EventTunnelFailed, want)[0].Message
}

func TestATunnelEventKeepsTheCauseOut(t *testing.T) {
	ctx := context.Background()
	attached := func(t *testing.T) (*deployFixture, *fakeTunnelProvider, *syncBuffer, model.Host) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		logs := &syncBuffer{}
		startDeployAgent(t, f, &deployAgent{}, f.host.ID)
		f.setDomain(t, f.host, "shop.example.com", 8080)
		_, err := f.AttachTunnel(ctx, f.actor, f.host, f.addTunnelCredential(t, "cf"))
		if err != nil {
			t.Fatalf("AttachTunnel: %v", err)
		}
		waitForEvents(t, f, model.EventTunnelConfigured, 1)
		f.waitBackground()
		f.log = slog.New(slog.NewTextHandler(logs, nil))
		h, err := f.ResolveHost(ctx, f.actor, f.host.ID)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		return f, provider, logs, h
	}

	t.Run("writing the routes", func(t *testing.T) {
		f, provider, logs, _ := attached(t)
		provider.mu.Lock()
		provider.ingressErr = errDial
		provider.mu.Unlock()
		f.setDomain(t, f.host, "api.example.com", 9090)
		withoutCause(t, tunnelFailure(t, f, 1), "the tunnel configuration", "10.0.0.1", logs)
	})

	t.Run("reading the connector's token", func(t *testing.T) {
		f, provider, logs, host := attached(t)
		provider.mu.Lock()
		provider.tokenErr = errDial
		provider.mu.Unlock()
		f.runTunnelConfiguration(ctx, f.orgID, host.ID)
		withoutCause(t, tunnelFailure(t, f, 1), "the tunnel configuration", "10.0.0.1", logs)
	})

	t.Run("no tunnel at the provider stays readable", func(t *testing.T) {
		f, _, _, host := attached(t)
		storetest.Exec(t, f.st, `UPDATE hosts SET tunnel_provider_id = '' WHERE id = $1`, host.ID)
		f.runTunnelConfiguration(ctx, f.orgID, host.ID)
		if got := tunnelFailure(t, f, 1); !strings.Contains(got, "has no tunnel at the provider") {
			t.Errorf("message = %q", got)
		}
	})
}

func TestARunbookStepKeepsTheCauseOut(t *testing.T) {
	ctx := context.Background()
	run := func(t *testing.T, step model.RunbookStep, broken string) (string, *syncBuffer) {
		f := newRunbookFixture(t)
		logs := &syncBuffer{}
		f.log = slog.New(slog.NewTextHandler(logs, nil))
		step.NeedsApproval = false
		runbook := f.addRunbook(t, "one", step)
		if broken != "" {
			storetest.Exec(t, f.st, broken)
		}
		started, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
		if err != nil {
			t.Fatalf("StartRunbook: %v", err)
		}
		done := f.settledRun(t, started.ID, model.RunFailed)
		return done.Results[0].Output, logs
	}
	restart := model.RunbookStep{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service"}

	t.Run("a read that fails", func(t *testing.T) {
		output, logs := run(t, restart, `ALTER TABLE hosts RENAME COLUMN ssh_address TO ssh_gone`)
		withoutCause(t, output, "the step", "ssh_address", logs)
	})

	t.Run("a host that is not there", func(t *testing.T) {
		missing := restart
		missing.Host = "nope"
		if output, _ := run(t, missing, ""); !strings.Contains(output, "not found") {
			t.Errorf("output = %q, want it to keep its text", output)
		}
	})
}

func TestAPreviewThatFailsForNoRefusalIsNotRecordedAsSkipped(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name, broken, host string
		skipped            bool
	}{
		{"the name's read fails", `ALTER TABLE projects RENAME COLUMN name TO name_gone`, "", false},
		{"the host's read fails", `ALTER TABLE hosts RENAME COLUMN ssh_address TO ssh_gone`, "", false},
		{"the host is not there", "", "nope", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreviewFixture(t)
			settings, err := f.org.PreviewSettings(ctx, f.app.ID)
			if err != nil {
				t.Fatalf("PreviewSettings: %v", err)
			}
			if tc.host != "" {
				settings.HostID = tc.host
			}
			if tc.broken != "" {
				storetest.Exec(t, f.st, tc.broken)
			}
			_, err = f.createPreview(ctx, f.org, f.app, settings, model.PreviewPullRequest, "acme/shop", 7, "", "a",
				sha("a"), PreviewActor, false, false)
			if (err == nil) != tc.skipped {
				t.Errorf("err = %v, want skipped %v", err, tc.skipped)
			}
			skips := eventsOfKind(t, f.fixture, model.EventPreviewSkipped)
			if (len(skips) == 1) != tc.skipped {
				t.Errorf("skip events = %+v, want skipped %v", skips, tc.skipped)
			}
			if tc.skipped && len(skips) == 1 && !strings.Contains(skips[0].Message, "not found") {
				t.Errorf("message = %q, want the state's own text", skips[0].Message)
			}
		})
	}
}

// A pull request previewed for two applications: the first one's failure is returned, and the second is still made.
func TestAFailedPreviewDoesNotStopTheNextApplications(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	other, err := f.AddApplication(ctx, f.actor, model.Application{
		ProjectID: f.app.ProjectID, EnvironmentID: f.app.EnvironmentID, Name: "zeta", Kind: model.KindCompose,
		Hosts: []string{f.host.ID}, SourceID: f.src.ID, Source: f.app.Source})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	yes, host := true, f.host.ID
	update := PreviewSettingsUpdate{Enabled: &yes, Host: &host}
	if _, err := f.SetPreviewSettings(ctx, f.actor, other.ID, update); err != nil {
		t.Fatalf("SetPreviewSettings: %v", err)
	}
	storetest.Exec(t, f.st,
		`ALTER TABLE previews ADD CONSTRAINT refuse_first CHECK (base_application_id <> '`+f.app.ID+`')`)

	_, err = f.hook(t, "pull_request", f.pullRequestEvent(8, "open", "eight", sha("8"), "acme/shop", "main"))
	if err == nil || !strings.Contains(err.Error(), "refuse_first") {
		t.Errorf("err = %v, want the first application's failure", err)
	}
	if got := f.previews(t); len(got) != 1 || got[0].BaseApplicationID != other.ID {
		t.Errorf("previews = %+v, want the second application's", got)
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
