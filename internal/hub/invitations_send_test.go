package hub

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const sendPublicURL = "https://hub.example.test"

type sentMail struct{ to, subject, body string }

// recordingMailer is a Mailer that records what it is given; it fails with err, or blocks until its context ends.
type recordingMailer struct {
	mu    sync.Mutex
	sent  []sentMail
	err   error
	block bool
}

func (m *recordingMailer) Send(ctx context.Context, to, subject, body string) error {
	if m.block {
		<-ctx.Done()
		return ctx.Err()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, sentMail{to, subject, body})
	return nil
}

func (m *recordingMailer) messages() []sentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]sentMail(nil), m.sent...)
}

func actionMessages(t *testing.T, st *store.Store, orgID string) []string {
	t.Helper()
	events, err := st.Org(orgID).Events(context.Background(), store.EventFilter{Kind: model.EventAction, Limit: 200})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Message)
	}
	return out
}

func TestCreateInvitationSends(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name       string
		mailer     func() *recordingMailer
		publicURL  string
		timeout    time.Duration
		want       InvitationDelivery
		wantSent   int
		wantSuffix string
	}{
		{"delivered", func() *recordingMailer { return &recordingMailer{} }, sendPublicURL, 0,
			InvitationDelivery{Sent: true}, 1, "; email sent"},
		{"a failing mailer leaves the row", func() *recordingMailer { return &recordingMailer{err: errors.New("smtp: 550")} },
			sendPublicURL, 0, InvitationDelivery{Reason: ReasonFailed}, 0, "; email not sent: delivery failed"},
		{"a blocked mailer is cut off by the deadline", func() *recordingMailer { return &recordingMailer{block: true} },
			sendPublicURL, 50 * time.Millisecond, InvitationDelivery{Reason: ReasonFailed}, 0,
			"; email not sent: delivery failed"},
		{"no mailer", nil, sendPublicURL, 0, InvitationDelivery{Reason: ReasonNoSMTP}, 0,
			"; email not sent: no SMTP server configured"},
		{"no public URL", func() *recordingMailer { return &recordingMailer{} }, "", 0,
			InvitationDelivery{Reason: ReasonNoPublic}, 0, "; email not sent: no public URL configured"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, orgID, _ := storetest.OrgFixture(t)
			logs := &syncBuffer{}
			cfg := Config{PublicURL: tc.publicURL, Logger: slog.New(slog.NewTextHandler(logs, nil))}
			var mailer *recordingMailer
			if tc.mailer != nil {
				mailer = tc.mailer()
				cfg.Mailer = mailer
			}
			svc := New(st, cfg, nil)
			if tc.timeout > 0 {
				svc.mailTimeout = tc.timeout
			}
			start := time.Now()
			inv, secret, got, err := svc.CreateInvitationAs(ctx, orgID, "op@host", "guest@example.test", model.RoleViewer)
			if err != nil {
				t.Fatalf("CreateInvitationAs: %v", err)
			}
			if time.Since(start) > 5*time.Second {
				t.Errorf("took %v, the deadline did not cut the send", time.Since(start))
			}
			if got != tc.want {
				t.Errorf("delivery = %+v, want %+v", got, tc.want)
			}
			if secret == "" || inv.Email != "guest@example.test" {
				t.Fatalf("the invitation and its secret must come back: %+v %q", inv, secret)
			}
			if live, err := st.Invitations(ctx, orgID); err != nil || len(live) != 1 {
				t.Errorf("the row must stand: %d, %v", len(live), err)
			}
			if mailer != nil && len(mailer.messages()) != tc.wantSent {
				t.Fatalf("messages = %d, want %d", len(mailer.messages()), tc.wantSent)
			}
			if tc.wantSent == 1 {
				m := mailer.messages()[0]
				link := sendPublicURL + "/invite/" + secret
				if m.to != "guest@example.test" || !strings.Contains(m.body, "\n"+link+"\n") {
					t.Errorf("message = %+v, want to the invited address with the link %s", m, link)
				}
				if byLink, err := st.InvitationBySecret(ctx, secret); err != nil || byLink.ID != inv.ID {
					t.Errorf("the secret in the link does not open the row: %v", err)
				}
			}
			messages := actionMessages(t, st, orgID)
			want := "invited guest@example.test as viewer" + tc.wantSuffix
			if len(messages) != 1 || messages[0] != want {
				t.Errorf("events = %q, want [%q]", messages, want)
			}
			if out := logs.String(); strings.Contains(out, secret) {
				t.Errorf("the log holds the secret")
			} else if tc.name == "a failing mailer leaves the row" && !strings.Contains(out, "guest@example.test") {
				t.Errorf("the log does not name the address: %s", out)
			}
		})
	}
}

func TestInvitationEmailsPerDay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	newHub := func(t *testing.T, cap int, mailer Mailer, clock *time.Time) (*Service, *store.Store, string) {
		st, orgID, _ := storetest.OrgFixture(t)
		return New(st, Config{Mailer: mailer, PublicURL: sendPublicURL, InvitationEmailsPerDay: cap,
			Clock: func() time.Time { return *clock }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
			nil), st, orgID
	}
	invite := func(t *testing.T, svc *Service, orgID, email string) InvitationDelivery {
		t.Helper()
		_, secret, d, err := svc.CreateInvitationAs(ctx, orgID, "op@host", email, model.RoleViewer)
		if err != nil || secret == "" {
			t.Fatalf("CreateInvitationAs(%s) = %q, %v", email, secret, err)
		}
		return d
	}
	t.Run("the fourth is created, linked and not sent", func(t *testing.T) {
		clock, mailer := base, &recordingMailer{}
		svc, st, orgID := newHub(t, 3, mailer, &clock)
		for _, e := range []string{"a@example.test", "b@example.test", "c@example.test"} {
			if d := invite(t, svc, orgID, e); !d.Sent {
				t.Fatalf("%s: %+v", e, d)
			}
		}
		if d := invite(t, svc, orgID, "d@example.test"); d.Sent || d.Reason != ReasonDailyLimit {
			t.Errorf("fourth = %+v, want %q", d, ReasonDailyLimit)
		}
		if n := len(mailer.messages()); n != 3 {
			t.Errorf("the mailer saw %d messages, want 3", n)
		}
		if got := actionMessages(t, st, orgID)[0]; got != "invited d@example.test as viewer; email not sent: daily limit reached" {
			t.Errorf("event = %q", got)
		}
		clock = base.Add(24*time.Hour + time.Second)
		if d := invite(t, svc, orgID, "e@example.test"); !d.Sent {
			t.Errorf("a day and a second later = %+v, want sent", d)
		}
	})
	t.Run("revoking and inviting again does not make room", func(t *testing.T) {
		clock, mailer := base, &recordingMailer{}
		svc, st, orgID := newHub(t, 3, mailer, &clock)
		for i := 0; i < 3; i++ {
			inv, _, d, err := svc.CreateInvitationAs(ctx, orgID, "op@host", "same@example.test", model.RoleViewer)
			if err != nil || !d.Sent {
				t.Fatalf("round %d: %+v, %v", i, d, err)
			}
			if err := st.DeleteInvitation(ctx, orgID, inv.ID); err != nil {
				t.Fatal(err)
			}
		}
		if d := invite(t, svc, orgID, "same@example.test"); d.Reason != ReasonDailyLimit {
			t.Errorf("fourth round = %+v, want %q", d, ReasonDailyLimit)
		}
	})
	t.Run("a failed delivery does not count", func(t *testing.T) {
		clock, mailer := base, &recordingMailer{err: errors.New("down")}
		svc, _, orgID := newHub(t, 3, mailer, &clock)
		for _, e := range []string{"a@example.test", "b@example.test", "c@example.test", "d@example.test"} {
			if d := invite(t, svc, orgID, e); d.Reason != ReasonFailed {
				t.Fatalf("%s: %+v", e, d)
			}
		}
		mailer.mu.Lock()
		mailer.err = nil
		mailer.mu.Unlock()
		for _, e := range []string{"e@example.test", "f@example.test", "g@example.test"} {
			if d := invite(t, svc, orgID, e); !d.Sent {
				t.Errorf("%s: %+v, want sent", e, d)
			}
		}
	})
	t.Run("another organization is not affected", func(t *testing.T) {
		clock, mailer := base, &recordingMailer{}
		svc, st, orgID := newHub(t, 1, mailer, &clock)
		other, err := st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		if d := invite(t, svc, orgID, "a@example.test"); !d.Sent {
			t.Fatalf("first: %+v", d)
		}
		if d := invite(t, svc, other.ID, "b@example.test"); !d.Sent {
			t.Errorf("the other organization = %+v, want sent", d)
		}
	})
	t.Run("a cap of zero sends ten, and they count against a cap", func(t *testing.T) {
		clock, mailer := base, &recordingMailer{}
		open, st, orgID := newHub(t, 0, mailer, &clock)
		for i := 0; i < 10; i++ {
			if d := invite(t, open, orgID, string(rune('a'+i))+"@example.test"); !d.Sent {
				t.Fatalf("invitation %d: %+v", i, d)
			}
		}
		capped := New(st, Config{Mailer: mailer, PublicURL: sendPublicURL, InvitationEmailsPerDay: 3,
			Clock: func() time.Time { return clock }}, nil)
		if d := invite(t, capped, orgID, "z@example.test"); d.Reason != ReasonDailyLimit {
			t.Errorf("with a cap = %+v, want %q", d, ReasonDailyLimit)
		}
	})
}
