package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/api"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/hub/web"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestHostedEndToEnd drives the paid product's own path through the same
// three surfaces the hub mounts: a visitor signs up, the organization they
// created runs into its plan's host limit, a lapsed subscription closes both
// doors while leaving the dashboard open, and enabling it again reopens them.
//
// The payment provider is deliberately absent. What a provider would do —
// setting and clearing disabled_at — is done here through the same Service
// methods its webhook reaches, so this test crosses every seam except the one
// internal/hub/api's webhook test already drives with a really signed body.
func TestHostedEndToEnd(t *testing.T) {
	st := storetest.Open(t)
	// The limit is the hub's own switch, and the store is where it is
	// compared: this is exactly what internal/cli sets from --hosted.
	st.EnforcePlanLimits = true
	svc := hub.New(st, hub.Config{Hosted: true}, nil)

	mux := http.NewServeMux()
	apiHandler := api.New(svc, "v-e2e", nil)
	mux.Handle("/api/", apiHandler)
	mux.Handle("/version", apiHandler)
	mux.Handle("/mcp", mcpserver.Handler(svc, "v-e2e", nil))
	dashboard, err := web.New(svc, "v-e2e", nil, nil)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	mux.Handle("/", dashboard)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// The jar is what carries the session /signup sets on to the pages that
	// follow it, exactly as a browser would.
	client := server.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client.Jar = jar
	ctx := context.Background()

	// 1. A visitor signs up. One request creates the user, the organization
	// and the owner membership, and comes back signed in.
	res, err := client.PostForm(server.URL+"/signup", url.Values{
		"organization": {"e2e-co"},
		"name":         {"E2E Owner"},
		"email":        {"e2e@example.com"},
		"password":     {"correct horse battery"},
	})
	if err != nil {
		t.Fatalf("POST /signup: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("POST /signup landed on %d, want the fleet page", res.StatusCode)
	}
	org, err := st.OrganizationByName(ctx, "e2e-co")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	if org.PlanID != "free" {
		t.Fatalf("PlanID = %q, want free", org.PlanID)
	}

	// 2. The billing page shows the plan the sign-up landed on.
	body := mustGet(t, client, server.URL+"/settings/billing")
	for _, want := range []string{"Free", "0 of 2"} {
		if !strings.Contains(body, want) {
			t.Errorf("the billing page does not show %q", want)
		}
	}

	// 3. The free plan allows two hosts and refuses the third.
	scoped := st.Org(org.ID)
	var hostSecret string
	for _, name := range []string{"e2e-web-1", "e2e-web-2"} {
		_, secret, err := scoped.AddHost(ctx, name)
		if err != nil {
			t.Fatalf("AddHost(%s): %v", name, err)
		}
		hostSecret = secret
	}
	_, _, err = scoped.AddHost(ctx, "e2e-web-3")
	var limit *model.PlanLimitError
	if !errors.As(err, &limit) || limit.Plan != "free" || limit.HostLimit != 2 {
		t.Fatalf("AddHost past the limit = %v, want a PlanLimitError for free/2", err)
	}

	// 4. Both doors work while the subscription does.
	token := mustToken(t, scoped, "e2e-reader", model.ScopeRead)
	if code := statusOf(t, client, server.URL+"/api/status", token); code != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want %d", code, http.StatusOK)
	}
	if code := reportStatus(t, client, server.URL, hostSecret); code != http.StatusOK {
		t.Fatalf("POST /api/agent/report = %d, want %d", code, http.StatusOK)
	}

	// 5. The subscription lapses. Both doors answer 402 and the data stays.
	if err := st.SetOrganizationDisabled(ctx, org.ID, time.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}
	if code := statusOf(t, client, server.URL+"/api/status", token); code != http.StatusPaymentRequired {
		t.Errorf("GET /api/status = %d, want %d", code, http.StatusPaymentRequired)
	}
	if code := reportStatus(t, client, server.URL, hostSecret); code != http.StatusPaymentRequired {
		t.Errorf("POST /api/agent/report = %d, want %d", code, http.StatusPaymentRequired)
	}
	hosts, err := scoped.ListHosts(ctx)
	if err != nil || len(hosts) != 2 {
		t.Errorf("ListHosts = %d hosts, %v; want the two that were there", len(hosts), err)
	}

	// 6. The dashboard still renders, with the banner that leads to paying.
	if page := mustGet(t, client, server.URL+"/"); !strings.Contains(page, "subscription lapsed") {
		t.Error("the fleet page carries no banner for a disabled organization")
	}

	// 7. Paying again — here, the operator's own override — reopens both.
	if err := svc.EnableOrganization(ctx, org.ID, "e2e"); err != nil {
		t.Fatalf("EnableOrganization: %v", err)
	}
	if code := statusOf(t, client, server.URL+"/api/status", token); code != http.StatusOK {
		t.Errorf("GET /api/status = %d, want %d", code, http.StatusOK)
	}
	if code := reportStatus(t, client, server.URL, hostSecret); code != http.StatusOK {
		t.Errorf("POST /api/agent/report = %d, want %d", code, http.StatusOK)
	}
}

// mustGet fetches a dashboard page with whatever session the jar holds.
func mustGet(t *testing.T, client *http.Client, target string) string {
	t.Helper()
	res, err := client.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want %d", target, res.StatusCode, http.StatusOK)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	return string(body)
}

// statusOf issues one bearer-authenticated GET and returns its status.
func statusOf(t *testing.T, client *http.Client, target, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer res.Body.Close()
	return res.StatusCode
}

// reportStatus posts one agent report and returns its status, which is what a
// host of a disabled organization meets.
func reportStatus(t *testing.T, client *http.Client, base, secret string) int {
	t.Helper()
	payload, err := json.Marshal(model.Report{Host: model.HostInfo{Hostname: "e2e-web-1"}})
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/agent/report", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST report: %v", err)
	}
	defer res.Body.Close()
	return res.StatusCode
}
