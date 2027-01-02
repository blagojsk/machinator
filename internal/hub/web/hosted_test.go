package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The dashboard in the hosted mode: the sign-up page that does not exist
// anywhere else, the billing page, and the banner an organization whose
// subscription lapsed carries on every page it can still reach.

// hostedFixture is a dashboard over a store in one of the two modes, with an
// organization holding an owner and a viewer.
type hostedFixture struct {
	handler http.Handler
	st      *store.Store
	svc     *hub.Service
	orgID   string
	owner   account
	viewer  account
}

func newHostedFixture(t *testing.T, hosted bool) *hostedFixture {
	t.Helper()
	st, orgID, _ := storetest.OrgFixture(t)
	// No provider: a hosted hub without one is a state a deployment is
	// deliberately in before an account exists, and it is the one the billing
	// page has to render without a checkout button.
	svc := hub.New(st, hub.Config{Hosted: hosted}, nil)
	handler, err := New(svc, "v0.1.0-test", nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f := &hostedFixture{handler: handler, st: st, svc: svc, orgID: orgID}
	f.owner = f.account(t, "owner@example.com", model.RoleOwner)
	f.viewer = f.account(t, "viewer@example.com", model.RoleViewer)
	return f
}

func (f *hostedFixture) account(t *testing.T, email string, role model.Role) account {
	t.Helper()
	ctx := context.Background()
	user, password, err := f.st.CreateUser(ctx, store.NewUser{Email: email, Name: email})
	if err != nil {
		t.Fatalf("CreateUser(%q): %v", email, err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, role); err != nil {
		t.Fatalf("AddMembership(%q): %v", email, err)
	}
	return account{user: user, password: password}
}

func (f *hostedFixture) get(t *testing.T, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *hostedFixture) post(t *testing.T, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *hostedFixture) signIn(t *testing.T, a account) *http.Cookie {
	t.Helper()
	rec := f.post(t, "/login", url.Values{"email": {a.user.Email}, "password": {a.password}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login as %s = %d, want %d", a.user.Email, rec.Code, http.StatusSeeOther)
	}
	c := cookieNamed(rec, sessionCookie)
	if c == nil {
		t.Fatalf("POST /login as %s set no session cookie", a.user.Email)
	}
	return c
}

func TestSignUpIsHostedOnly(t *testing.T) {
	t.Run("self-hosted has no sign-up", func(t *testing.T) {
		f := newHostedFixture(t, false)
		if rec := f.get(t, "/signup"); rec.Code != http.StatusNotFound {
			t.Errorf("GET /signup = %d, want %d", rec.Code, http.StatusNotFound)
		}
		if rec := f.post(t, "/signup", url.Values{}); rec.Code != http.StatusNotFound {
			t.Errorf("POST /signup = %d, want %d", rec.Code, http.StatusNotFound)
		}
		// And the sign-in page does not invite anyone to it.
		rec := f.get(t, "/login")
		if strings.Contains(rec.Body.String(), "/signup") {
			t.Error("GET /login links to /signup on a hub that has no sign-up")
		}
	})

	t.Run("hosted has one", func(t *testing.T) {
		f := newHostedFixture(t, true)
		rec := f.get(t, "/signup")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /signup = %d, want %d", rec.Code, http.StatusOK)
		}
		for _, field := range []string{`name="organization"`, `name="email"`, `name="password"`} {
			if !strings.Contains(rec.Body.String(), field) {
				t.Errorf("GET /signup does not render %s", field)
			}
		}
		if !strings.Contains(f.get(t, "/login").Body.String(), "/signup") {
			t.Error("GET /login does not link to /signup on a hosted hub")
		}
	})
}

func TestSignUpCreatesAnOrganizationAndSignsIn(t *testing.T) {
	f := newHostedFixture(t, true)
	ctx := context.Background()
	form := url.Values{
		"organization": {"newco"},
		"name":         {"New Owner"},
		"email":        {"new@example.com"},
		"password":     {"correct horse battery"},
	}

	rec := f.post(t, "/signup", form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signup = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body)
	}
	session := cookieNamed(rec, sessionCookie)
	if session == nil || session.Value == "" {
		t.Fatal("POST /signup set no session cookie")
	}

	org, err := f.st.OrganizationByName(ctx, "newco")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	if org.PlanID != "free" {
		t.Errorf("PlanID = %q, want free", org.PlanID)
	}
	user, err := f.st.UserByEmail(ctx, "new@example.com")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	memberships, err := f.st.MembershipsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("MembershipsForUser: %v", err)
	}
	if len(memberships) != 1 || memberships[0].Role != model.RoleOwner ||
		memberships[0].Organization.ID != org.ID {
		t.Fatalf("memberships = %+v, want one owner membership of %s", memberships, org.ID)
	}

	// The cookie it set is a session: the fleet page renders for it.
	if page := f.get(t, "/", session); page.Code != http.StatusOK {
		t.Errorf("GET / after signing up = %d, want %d", page.Code, http.StatusOK)
	}

	t.Run("refusals", func(t *testing.T) {
		tests := []struct {
			name string
			form url.Values
			want int
			says string
		}{
			{
				name: "the organization name is taken",
				form: url.Values{"organization": {"newco"}, "email": {"other@example.com"},
					"password": {"correct horse battery"}},
				want: http.StatusConflict,
				says: "taken",
			},
			{
				name: "the email has an account",
				form: url.Values{"organization": {"otherco"}, "email": {"new@example.com"},
					"password": {"correct horse battery"}},
				want: http.StatusConflict,
				says: "already has an account",
			},
			{
				name: "the password is too short",
				form: url.Values{"organization": {"shortco"}, "email": {"short@example.com"},
					"password": {"short"}},
				want: http.StatusBadRequest,
				says: "12 characters",
			},
			{
				name: "there is no organization name",
				form: url.Values{"email": {"none@example.com"}, "password": {"correct horse battery"}},
				want: http.StatusBadRequest,
				says: "organization name is required",
			},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				rec := f.post(t, "/signup", tc.form)
				if rec.Code != tc.want {
					t.Fatalf("POST /signup = %d, want %d", rec.Code, tc.want)
				}
				if !strings.Contains(rec.Body.String(), tc.says) {
					t.Errorf("POST /signup does not say %q: %s", tc.says, rec.Body)
				}
				if name := tc.form.Get("organization"); name != "" && name != "newco" {
					if _, err := f.st.OrganizationByName(context.Background(), name); err == nil {
						t.Errorf("organization %q exists after a refused sign-up", name)
					}
				}
			})
		}
	})
}

func TestBillingPage(t *testing.T) {
	t.Run("self-hosted has none", func(t *testing.T) {
		f := newHostedFixture(t, false)
		session := f.signIn(t, f.owner)
		if rec := f.get(t, "/settings/billing", session); rec.Code != http.StatusNotFound {
			t.Errorf("GET /settings/billing = %d, want %d", rec.Code, http.StatusNotFound)
		}
		if strings.Contains(f.get(t, "/", session).Body.String(), "/settings/billing") {
			t.Error("the nav links to billing on a hub that has none")
		}
	})

	t.Run("an owner sees the plan", func(t *testing.T) {
		f := newHostedFixture(t, true)
		session := f.signIn(t, f.owner)
		rec := f.get(t, "/settings/billing", session)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /settings/billing = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		for _, want := range []string{"Free", "0 of 2", "Starter", "Fleet", "not configured"} {
			if !strings.Contains(body, want) {
				t.Errorf("the billing page does not show %q: %s", want, body)
			}
		}
		// No provider, so nothing offers to take money.
		if strings.Contains(body, "/settings/billing/checkout") {
			t.Error("a checkout button is offered with no provider configured")
		}
		// Nor to give it back: a subscription row can outlive the provider
		// that sold it -- a hosted deployment that temporarily removes its
		// configuration -- and submitting a cancellation nothing can reach
		// would only ever answer 502.
		if err := f.st.Org(f.orgID).SetSubscription(context.Background(), model.Subscription{
			PlanID: "starter", Status: "ACTIVE", Provider: "agentaos", ProviderRef: "sub_1",
		}); err != nil {
			t.Fatalf("SetSubscription: %v", err)
		}
		body = f.get(t, "/settings/billing", session).Body.String()
		if strings.Contains(body, "/settings/billing/cancel") {
			t.Error("a cancel button is offered with no provider configured")
		}
		if !strings.Contains(f.get(t, "/", session).Body.String(), "/settings/billing") {
			t.Error("the nav does not link an owner to billing")
		}
	})

	t.Run("a viewer may not", func(t *testing.T) {
		f := newHostedFixture(t, true)
		session := f.signIn(t, f.viewer)
		rec := f.get(t, "/settings/billing", session)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET /settings/billing = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("Content-Type = %q, want an HTML page", ct)
		}
		if strings.Contains(f.get(t, "/", session).Body.String(), "/settings/billing") {
			t.Error("the nav links a viewer to a page they may not see")
		}
	})

	t.Run("checkout needs a provider", func(t *testing.T) {
		f := newHostedFixture(t, true)
		session := f.signIn(t, f.owner)
		rec := f.post(t, "/settings/billing/checkout", url.Values{"plan": {"starter"}}, session)
		if rec.Code != http.StatusBadGateway {
			t.Errorf("POST /settings/billing/checkout = %d, want %d", rec.Code, http.StatusBadGateway)
		}
	})

	// A checkout buys a second subscription, so only a bigger plan is on
	// offer. The page draws no button for the others, and posting the form by
	// hand is refused in the same words rather than sent to the provider.
	t.Run("a plan that is not an upgrade is refused", func(t *testing.T) {
		f := newHostedFixture(t, true)
		if err := f.st.SetOrganizationPlan(context.Background(), f.orgID, "fleet"); err != nil {
			t.Fatalf("SetOrganizationPlan: %v", err)
		}
		session := f.signIn(t, f.owner)
		if body := f.get(t, "/settings/billing", session).Body.String(); strings.Contains(body, "Choose Starter") {
			t.Error("the billing page offers a plan below the one the organization is on")
		}
		rec := f.post(t, "/settings/billing/checkout", url.Values{"plan": {"starter"}}, session)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /settings/billing/checkout = %d, want %d", rec.Code, http.StatusBadRequest)
		}
		if !strings.Contains(rec.Body.String(), "not an upgrade") {
			t.Errorf("the refusal does not say why: %s", rec.Body)
		}
	})
}

func TestDisabledOrganizationStillRendersWithABanner(t *testing.T) {
	f := newHostedFixture(t, true)
	session := f.signIn(t, f.owner)
	if body := f.get(t, "/", session).Body.String(); strings.Contains(body, "subscription lapsed") {
		t.Fatal("the fleet page carries the banner before anything lapsed")
	}
	if err := f.st.SetOrganizationDisabled(context.Background(), f.orgID, time.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}

	for _, path := range []string{"/", "/events", "/checks", "/settings/billing"} {
		t.Run(path, func(t *testing.T) {
			rec := f.get(t, path, session)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want %d", path, rec.Code, http.StatusOK)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "subscription lapsed") {
				t.Errorf("GET %s carries no banner: %s", path, body)
			}
			if !strings.Contains(body, "/settings/billing") {
				t.Errorf("GET %s does not link the banner to billing", path)
			}
		})
	}
}
