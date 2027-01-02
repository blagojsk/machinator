package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/payments/agentaos"
)

// The hosted mode over the API: the webhook route that only exists there, and
// the 402 both doors answer for an organization whose subscription lapsed.
//
// It builds its own hub rather than newTestHub's, because what is under test
// is how a hub started hosted differs from one that was not.

const (
	webhookSecret = "whsec_test_secret"
	apiKey        = "sk_test_key"
	planRef       = "pl_starter"
)

// hostedHub is an API server over a store, in whichever mode the test asked
// for, with one organization holding a host and a read token.
type hostedHub struct {
	server     *httptest.Server
	st         *store.Store
	svc        *hub.Service
	orgID      string
	hostSecret string
	readToken  string
}

// newHostedHub builds one. A provider is configured whenever hosted is true,
// so the webhook route has a signature to verify against.
func newHostedHub(t *testing.T, hosted bool) *hostedHub {
	t.Helper()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)

	var bill *billing.Billing
	if hosted {
		provider, err := billing.NewProvider(billing.Config{
			Provider: billing.ProviderAgentaOS, Key: apiKey, WebhookSecret: webhookSecret,
			// The adapter is never called out to here: every test in this
			// file drives the webhook, which reaches nothing.
			BaseURL: "https://agentaos.invalid",
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		bill = billing.New(st, provider, true, "https://hub.example", nil, nil)
	}
	svc := hub.New(st, hub.Config{Hosted: hosted, Billing: bill}, nil)

	_, hostSecret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	_, readSecret, err := org.CreateToken(ctx, "reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	server := httptest.NewServer(New(svc, testVersion, nil))
	t.Cleanup(server.Close)
	return &hostedHub{
		server: server, st: st, svc: svc, orgID: orgID,
		hostSecret: hostSecret, readToken: readSecret,
	}
}

// signedWebhook posts one body to the webhook route, signed the way AgentaOS
// signs: t=<seconds>,v1=<hex HMAC-SHA256 of "<t>.<raw body>">.
func (h *hostedHub) signedWebhook(t *testing.T, provider, body string, at time.Time, secret string) *http.Response {
	t.Helper()
	timestamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write([]byte(body))
	req, err := http.NewRequest(http.MethodPost,
		h.server.URL+"/api/billing/webhook/"+provider, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(agentaos.SignatureHeader,
		fmt.Sprintf("t=%s,v1=%s", timestamp, hex.EncodeToString(mac.Sum(nil))))
	res, err := h.server.Client().Do(req)
	if err != nil {
		t.Fatalf("POST webhook: %v", err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

// sellStarter puts a payment link on the starter plan and opens a checkout for
// the organization, which is what leaves the row a subscription webhook binds
// itself to.
func (h *hostedHub) sellStarter(t *testing.T, customer string) {
	t.Helper()
	ctx := context.Background()
	plan, err := h.st.PlanByID(ctx, "starter")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	plan.ProviderPlanRef = planRef
	if _, err := h.st.SetPlan(ctx, plan); err != nil {
		t.Fatalf("SetPlan: %v", err)
	}
	if err := h.st.Org(h.orgID).SetSubscription(ctx, model.Subscription{
		PlanID: "starter", Status: "INCOMPLETE", Provider: agentaos.ProviderID, CustomerRef: customer,
	}); err != nil {
		t.Fatalf("SetSubscription: %v", err)
	}
}

func TestBillingWebhook(t *testing.T) {
	const customer = "buyer@example.com"
	body := `{"type":"subscription.created","data":{"id":"sub_1","status":"active",` +
		`"linkId":"` + planRef + `","currency":"EUR","amountMinor":900,` +
		`"currentPeriodEnd":"2030-01-01T00:00:00Z","customerEmail":"` + customer + `"}}`

	t.Run("a signed delivery is applied once", func(t *testing.T) {
		h := newHostedHub(t, true)
		h.sellStarter(t, customer)
		now := time.Now()

		res := h.signedWebhook(t, agentaos.ProviderID, body, now, webhookSecret)
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("POST webhook = %d, want %d", res.StatusCode, http.StatusNoContent)
		}
		sub, err := h.st.Org(h.orgID).Subscription(context.Background())
		if err != nil {
			t.Fatalf("Subscription: %v", err)
		}
		if sub.ProviderRef != "sub_1" || sub.Status != "ACTIVE" {
			t.Errorf("subscription = %+v, want sub_1/ACTIVE", sub)
		}

		// The same delivery again — same body, same timestamp, so the same
		// synthesised event id — is accepted and changes nothing.
		before := sub
		if res := h.signedWebhook(t, agentaos.ProviderID, body, now, webhookSecret); res.StatusCode != http.StatusNoContent {
			t.Fatalf("redelivery = %d, want %d", res.StatusCode, http.StatusNoContent)
		}
		after, err := h.st.Org(h.orgID).Subscription(context.Background())
		if err != nil {
			t.Fatalf("Subscription: %v", err)
		}
		if !after.UpdatedAt.Equal(before.UpdatedAt) {
			t.Errorf("UpdatedAt moved on a redelivery: %v then %v", before.UpdatedAt, after.UpdatedAt)
		}
		// One activation, not two: the event log is what alerting reads.
		events, err := h.st.Org(h.orgID).Events(context.Background(), store.EventFilter{
			Kind: model.EventSubscriptionActivated, Limit: 10})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		if len(events) != 1 {
			t.Errorf("activation events = %d, want 1", len(events))
		}
	})

	t.Run("a body signed with the wrong secret is refused", func(t *testing.T) {
		h := newHostedHub(t, true)
		h.sellStarter(t, customer)
		res := h.signedWebhook(t, agentaos.ProviderID, body, time.Now(), "whsec_not_the_secret")
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST webhook = %d, want %d", res.StatusCode, http.StatusBadRequest)
		}
		sub, err := h.st.Org(h.orgID).Subscription(context.Background())
		if err != nil {
			t.Fatalf("Subscription: %v", err)
		}
		if sub.ProviderRef != "" {
			t.Errorf("ProviderRef = %q, want nothing applied", sub.ProviderRef)
		}
	})

	t.Run("an unsigned body is refused", func(t *testing.T) {
		h := newHostedHub(t, true)
		res, err := h.server.Client().Post(
			h.server.URL+"/api/billing/webhook/"+agentaos.ProviderID, "application/json", bytes.NewReader([]byte(body)))
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("POST webhook = %d, want %d", res.StatusCode, http.StatusBadRequest)
		}
	})

	t.Run("a provider this hub does not use is not found", func(t *testing.T) {
		h := newHostedHub(t, true)
		res := h.signedWebhook(t, "someone-else", body, time.Now(), webhookSecret)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("POST webhook = %d, want %d", res.StatusCode, http.StatusNotFound)
		}
	})

	t.Run("a delivery for a subscription nobody holds is acknowledged", func(t *testing.T) {
		h := newHostedHub(t, true)
		res := h.signedWebhook(t, agentaos.ProviderID, body, time.Now(), webhookSecret)
		if res.StatusCode != http.StatusNoContent {
			t.Errorf("POST webhook = %d, want %d", res.StatusCode, http.StatusNoContent)
		}
	})

	t.Run("the route does not exist on a self-hosted hub", func(t *testing.T) {
		h := newHostedHub(t, false)
		res := h.signedWebhook(t, agentaos.ProviderID, body, time.Now(), webhookSecret)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("POST webhook = %d, want %d", res.StatusCode, http.StatusNotFound)
		}
	})
}

func TestLapsedOrganizationIsRefusedWithPaymentRequired(t *testing.T) {
	h := newHostedHub(t, true)
	ctx := context.Background()

	// Both doors work while the organization is open.
	if code, _ := h.get(t, "/api/status", h.readToken); code != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want %d", code, http.StatusOK)
	}
	if code, _ := h.report(t, h.hostSecret); code != http.StatusOK {
		t.Fatalf("POST /api/agent/report = %d, want %d", code, http.StatusOK)
	}

	if err := h.st.SetOrganizationDisabled(ctx, h.orgID, time.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}

	t.Run("api", func(t *testing.T) {
		code, body := h.get(t, "/api/status", h.readToken)
		if code != http.StatusPaymentRequired {
			t.Fatalf("GET /api/status = %d, want %d", code, http.StatusPaymentRequired)
		}
		if body["error"] != "subscription lapsed" {
			t.Errorf("error = %q, want %q", body["error"], "subscription lapsed")
		}
	})

	t.Run("agent report", func(t *testing.T) {
		code, body := h.report(t, h.hostSecret)
		if code != http.StatusPaymentRequired {
			t.Fatalf("POST /api/agent/report = %d, want %d", code, http.StatusPaymentRequired)
		}
		if body["error"] != "subscription lapsed" {
			t.Errorf("error = %q, want %q", body["error"], "subscription lapsed")
		}
	})

	t.Run("an unknown token is still 401", func(t *testing.T) {
		if code, _ := h.get(t, "/api/status", "not-a-token"); code != http.StatusUnauthorized {
			t.Errorf("GET /api/status = %d, want %d", code, http.StatusUnauthorized)
		}
	})

	t.Run("enabling it again reopens both doors", func(t *testing.T) {
		if err := h.svc.EnableOrganization(ctx, h.orgID, "test"); err != nil {
			t.Fatalf("EnableOrganization: %v", err)
		}
		if code, _ := h.get(t, "/api/status", h.readToken); code != http.StatusOK {
			t.Errorf("GET /api/status = %d, want %d", code, http.StatusOK)
		}
		if code, _ := h.report(t, h.hostSecret); code != http.StatusOK {
			t.Errorf("POST /api/agent/report = %d, want %d", code, http.StatusOK)
		}
	})
}

func TestSelfHostedNeverRefusesForPayment(t *testing.T) {
	h := newHostedHub(t, false)
	// disabled_at is set even though nothing in this mode would ever set it:
	// the point is that a self-hosted hub does not consult it.
	if err := h.st.SetOrganizationDisabled(context.Background(), h.orgID, time.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}
	if code, _ := h.get(t, "/api/status", h.readToken); code != http.StatusOK {
		t.Errorf("GET /api/status = %d, want %d", code, http.StatusOK)
	}
	if code, _ := h.report(t, h.hostSecret); code != http.StatusOK {
		t.Errorf("POST /api/agent/report = %d, want %d", code, http.StatusOK)
	}
}

// get issues an authenticated GET and decodes whatever JSON object came back.
func (h *hostedHub) get(t *testing.T, path, token string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.server.URL+path, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := h.server.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	body := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&body)
	return res.StatusCode, body
}

// report posts one agent report, which is the endpoint a disabled
// organization's hosts meet.
func (h *hostedHub) report(t *testing.T, secret string) (int, map[string]any) {
	t.Helper()
	payload, err := json.Marshal(model.Report{Host: model.HostInfo{Hostname: "web-1"}})
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, h.server.URL+"/api/agent/report", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := h.server.Client().Do(req)
	if err != nil {
		t.Fatalf("POST report: %v", err)
	}
	defer res.Body.Close()
	body := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&body)
	return res.StatusCode, body
}

func TestPlanLimitAnswersPaymentRequired(t *testing.T) {
	// There is no endpoint that creates a host yet, so this asserts the
	// mapping itself: the error the store raises past a plan's limit is the
	// 402 body the hosted-mode spec promises, ready for the first endpoint
	// that can hit it.
	rec := httptest.NewRecorder()
	writePlanLimit(rec, &model.PlanLimitError{Plan: "free", HostLimit: 2})
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusPaymentRequired)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["error"] != "plan limit reached" || body["plan"] != "free" || body["host_limit"] != float64(2) {
		t.Errorf("body = %v, want the plan limit shape", body)
	}
}

func TestOrganizationRoute(t *testing.T) {
	t.Run("a self-hosted hub answers the free plan with no limit", func(t *testing.T) {
		h := newHostedHub(t, false)
		code, got := h.get(t, "/api/organization", h.readToken)
		if code != http.StatusOK {
			t.Fatalf("GET /api/organization = %d, want %d", code, http.StatusOK)
		}
		if got["id"] != h.orgID || got["plan_id"] != "free" || got["host_limit"] != float64(0) ||
			got["subscription_status"] != "none" || got["hosts_used"] != float64(1) {
			t.Errorf("organization = %v", got)
		}
	})

	t.Run("a hosted hub answers its plan's limit and the hosts used", func(t *testing.T) {
		h := newHostedHub(t, true)
		ctx := context.Background()
		if err := h.st.SetOrganizationPlan(ctx, h.orgID, "starter"); err != nil {
			t.Fatalf("SetOrganizationPlan: %v", err)
		}
		plan, err := h.st.PlanByID(ctx, "starter")
		if err != nil {
			t.Fatalf("PlanByID: %v", err)
		}
		code, got := h.get(t, "/api/organization", h.readToken)
		if code != http.StatusOK {
			t.Fatalf("GET /api/organization = %d, want %d", code, http.StatusOK)
		}
		if got["plan_id"] != "starter" || got["host_limit"] != float64(plan.HostLimit) ||
			got["hosts_used"] != float64(1) {
			t.Errorf("organization = %v, want plan starter with limit %d and 1 host used", got, plan.HostLimit)
		}
		if plan.HostLimit == 0 {
			t.Error("the starter plan has no host limit, so this case proves nothing")
		}
	})

	t.Run("no bearer is unauthorized", func(t *testing.T) {
		h := newHostedHub(t, false)
		if code, _ := h.get(t, "/api/organization", ""); code != http.StatusUnauthorized {
			t.Errorf("GET /api/organization = %d, want %d", code, http.StatusUnauthorized)
		}
	})

	t.Run("each organization reads its own", func(t *testing.T) {
		h := newTestHub(t)
		own := decode[hub.OrganizationView](t, h.do("GET", "/api/organization", h.readToken, nil))
		other := decode[hub.OrganizationView](t, h.do("GET", "/api/organization", h.bReadToken, nil))
		if own.ID != h.orgID || other.ID != h.bOrgID || own.ID == other.ID {
			t.Errorf("own = %q, other = %q, want %q and %q", own.ID, other.ID, h.orgID, h.bOrgID)
		}
		if other.Name != "other" {
			t.Errorf("other's name = %q, want other", other.Name)
		}
	})
}
