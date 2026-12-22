package tunnel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// cloudflareRequest is one request [cloudflareFixture] saw, kept for a test
// to assert against: the method and path every test cares about, the query
// a GET carries, and the raw body a POST, PUT or PATCH carries, decoded by
// the test into whatever shape it expects.
type cloudflareRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
}

// decode unmarshals the request's body into out, failing the test on a
// malformed body rather than a wrong assertion further down.
func (r cloudflareRequest) decode(t *testing.T, out any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, out); err != nil {
		t.Fatalf("decode request body %q: %v", r.Body, err)
	}
}

// cloudflareCreds is the account, zone and token a test uses when it does not
// care about a different one.
func cloudflareCreds(token string) model.TunnelCredentialConfig {
	return model.TunnelCredentialConfig{AccountID: "acct1", ZoneID: "zone1", APIToken: token}
}

// cloudflareFixture starts a test server standing in for Cloudflare's API,
// serving one testdata file per route the way [digitalOceanFixture] and
// [hetznerFixture] do for the other providers in internal/hub/cloud. It
// hands back every request it saw so a test can assert on the exact calls a
// [tunnel.Provider] method made, not just its return value.
//
// A tunnel create branches on the name it is asked to create, since that is
// the one field a caller controls on the request: "with-token" answers with
// a tunnel whose token is already on it, "no-id" answers with a tunnel
// missing its id, and anything else answers the way a fresh Cloudflare
// account does -- no token, forcing CreateTunnel to read it separately. A
// DNS lookup branches the same way on the name being looked up.
func cloudflareFixture(t *testing.T, cfg model.TunnelCredentialConfig) (tunnel.Provider, *[]cloudflareRequest) {
	t.Helper()
	var requests []cloudflareRequest
	record := func(r *http.Request) []byte {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		requests = append(requests, cloudflareRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: body})
		return body
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /accounts/{account}/cfd_tunnel", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		if got := r.PathValue("account"); got != cfg.AccountID {
			t.Errorf("account = %q, want %q", got, cfg.AccountID)
		}
		body := record(r)
		var decoded struct {
			Name      string `json:"name"`
			ConfigSrc string `json:"config_src"`
		}
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("decode create body: %v", err)
		}
		if decoded.ConfigSrc != "cloudflare" {
			t.Errorf("config_src = %q, want cloudflare", decoded.ConfigSrc)
		}
		switch decoded.Name {
		case "with-token":
			writeCloudflareFixture(t, w, "cloudflare_create_with_token.json")
		case "no-id":
			writeCloudflareFixture(t, w, "cloudflare_create_no_id.json")
		default:
			writeCloudflareFixture(t, w, "cloudflare_create.json")
		}
	})
	mux.HandleFunc("GET /accounts/{account}/cfd_tunnel/{id}/token", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		requests = append(requests, cloudflareRequest{Method: r.Method, Path: r.URL.Path})
		switch r.PathValue("id") {
		case "invalid":
			w.WriteHeader(http.StatusForbidden)
			writeCloudflareFixture(t, w, "cloudflare_error.json")
		case "soft-fail":
			// No explicit WriteHeader: a 200 whose body still says
			// success:false, which is Cloudflare's other way of refusing.
			writeCloudflareFixture(t, w, "cloudflare_error.json")
		case "garbage":
			io.WriteString(w, "this is not json at all")
		case "wrong-shape":
			io.WriteString(w, `{"success":true,"result":{}}`)
		case "no-token":
			io.WriteString(w, `{"success":true,"result":""}`)
		default:
			writeCloudflareFixture(t, w, "cloudflare_token.json")
		}
	})
	mux.HandleFunc("PUT /accounts/{account}/cfd_tunnel/{id}/configurations", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		record(r)
		writeCloudflareFixture(t, w, "cloudflare_configurations.json")
	})
	mux.HandleFunc("DELETE /accounts/{account}/cfd_tunnel/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		requests = append(requests, cloudflareRequest{Method: r.Method, Path: r.URL.Path})
		writeCloudflareFixture(t, w, "cloudflare_delete.json")
	})
	mux.HandleFunc("GET /zones/{zone}/dns_records", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		if got := r.PathValue("zone"); got != cfg.ZoneID {
			t.Errorf("zone = %q, want %q", got, cfg.ZoneID)
		}
		requests = append(requests, cloudflareRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
		switch r.URL.Query().Get("name") {
		case "old.example.com":
			writeCloudflareFixture(t, w, "cloudflare_dns_existing.json")
		case "correct.example.com":
			writeCloudflareFixture(t, w, "cloudflare_dns_correct.json")
		default:
			writeCloudflareFixture(t, w, "cloudflare_dns_empty.json")
		}
	})
	mux.HandleFunc("POST /zones/{zone}/dns_records", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		record(r)
		writeCloudflareFixture(t, w, "cloudflare_dns_record.json")
	})
	mux.HandleFunc("PATCH /zones/{zone}/dns_records/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		record(r)
		writeCloudflareFixture(t, w, "cloudflare_ok.json")
	})
	mux.HandleFunc("DELETE /zones/{zone}/dns_records/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, cfg.APIToken)
		requests = append(requests, cloudflareRequest{Method: r.Method, Path: r.URL.Path})
		writeCloudflareFixture(t, w, "cloudflare_ok.json")
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return tunnel.NewCloudflare(srv.URL, cfg, srv.Client(), nil), &requests
}

func TestCloudflareCreateTunnel(t *testing.T) {
	t.Parallel()
	provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
	got, err := provider.CreateTunnel(context.Background(), "with-token")
	if err != nil {
		t.Fatalf("CreateTunnel: %v", err)
	}
	want := tunnel.Tunnel{ID: "a1b2c3d4-a4ef-4643-bbbc-4a0ed4fc8415", Name: "with-token", Token: "cf-connector-token-abc123"}
	if got != want {
		t.Errorf("CreateTunnel = %+v, want %+v", got, want)
	}

	if len(*requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(*requests))
	}
	req := (*requests)[0]
	if req.Method != http.MethodPost || req.Path != "/accounts/acct1/cfd_tunnel" {
		t.Errorf("request = %s %s, want POST /accounts/acct1/cfd_tunnel", req.Method, req.Path)
	}
	var body struct {
		Name      string `json:"name"`
		ConfigSrc string `json:"config_src"`
	}
	req.decode(t, &body)
	if body.Name != "with-token" || body.ConfigSrc != "cloudflare" {
		t.Errorf("request body = %+v, want name=with-token config_src=cloudflare", body)
	}
}

// TestCloudflareCreateTunnelFetchesTokenWhenMissing covers Cloudflare's own
// behaviour on an account whose tunnel create predates the API version that
// returns a token inline: CreateTunnel must fall back to
// GET .../{id}/token rather than hand back a tunnel with no token at all.
func TestCloudflareCreateTunnelFetchesTokenWhenMissing(t *testing.T) {
	t.Parallel()
	provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
	got, err := provider.CreateTunnel(context.Background(), "machinator-nat-1-a1b2c3d4")
	if err != nil {
		t.Fatalf("CreateTunnel: %v", err)
	}
	wantToken := cloudflareFixtureString(t, "cloudflare_token.json")
	want := tunnel.Tunnel{ID: "f70ff985-a4ef-4643-bbbc-4a0ed4fc8415", Name: "machinator-nat-1-a1b2c3d4", Token: wantToken}
	if got != want {
		t.Errorf("CreateTunnel = %+v, want %+v", got, want)
	}

	var sawTokenFetch bool
	for _, req := range *requests {
		if req.Method == http.MethodGet && req.Path == "/accounts/acct1/cfd_tunnel/f70ff985-a4ef-4643-bbbc-4a0ed4fc8415/token" {
			sawTokenFetch = true
		}
	}
	if !sawTokenFetch {
		t.Errorf("no GET to the token endpoint; requests = %+v", *requests)
	}
}

// TestCloudflareCreateTunnelNoIDIsError is the other half of that fallback:
// a create whose result carries no id at all is not a tunnel to fetch a
// token for, so CreateTunnel must refuse before it tries.
func TestCloudflareCreateTunnelNoIDIsError(t *testing.T) {
	t.Parallel()
	provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
	_, err := provider.CreateTunnel(context.Background(), "no-id")
	if err == nil {
		t.Fatal("CreateTunnel: want an error")
	}
	var cerr *tunnel.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("error is %T, want *tunnel.Error", err)
	}
	if cerr.Status != http.StatusOK {
		t.Errorf("Status = %d, want 200", cerr.Status)
	}
	if !cerr.Unreadable {
		t.Error("Unreadable = false, want true")
	}

	for _, req := range *requests {
		if req.Method == http.MethodGet {
			t.Errorf("CreateTunnel fetched a token for a tunnel with no id: %+v", req)
		}
	}
}

func TestCloudflareSetIngress(t *testing.T) {
	t.Parallel()
	provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
	ingress := []tunnel.Ingress{
		{Hostname: "app.example.com", Service: tunnel.ProxyService},
		{Hostname: "api.example.com", Service: tunnel.ProxyService},
	}
	if err := provider.SetIngress(context.Background(), "tunnel-1", ingress); err != nil {
		t.Fatalf("SetIngress: %v", err)
	}

	if len(*requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(*requests))
	}
	req := (*requests)[0]
	if req.Method != http.MethodPut || req.Path != "/accounts/acct1/cfd_tunnel/tunnel-1/configurations" {
		t.Errorf("request = %s %s, want PUT .../tunnel-1/configurations", req.Method, req.Path)
	}

	var body struct {
		Config struct {
			Ingress []struct {
				Hostname string `json:"hostname,omitempty"`
				Service  string `json:"service"`
			} `json:"ingress"`
		} `json:"config"`
	}
	req.decode(t, &body)
	want := []struct {
		Hostname string
		Service  string
	}{
		{Hostname: "app.example.com", Service: tunnel.ProxyService},
		{Hostname: "api.example.com", Service: tunnel.ProxyService},
		{Hostname: "", Service: "http_status:404"},
	}
	got := body.Config.Ingress
	if len(got) != len(want) {
		t.Fatalf("ingress = %+v, want %+v", got, want)
	}
	for i, rule := range got {
		if rule.Hostname != want[i].Hostname || rule.Service != want[i].Service {
			t.Errorf("ingress[%d] = %+v, want %+v", i, rule, want[i])
		}
	}
}

// TestCloudflareSetDNS covers SetDNS's three outcomes for one hostname: no
// record yet, a record whose content is wrong, and a record already correct.
// Each case gets its own fixture server so the requests one hostname
// produces are never confused with another's.
func TestCloudflareSetDNS(t *testing.T) {
	t.Parallel()
	const tunnelID = "f70ff985-a4ef-4643-bbbc-4a0ed4fc8415"
	wantContent := tunnelID + ".cfargotunnel.com"

	cases := []struct {
		name      string
		hostname  string
		wantPost  bool
		wantPatch bool
	}{
		{name: "creates a record when none exists", hostname: "new.example.com", wantPost: true},
		{name: "patches a record whose content differs", hostname: "old.example.com", wantPatch: true},
		{name: "sends nothing when the record is already correct", hostname: "correct.example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
			if err := provider.SetDNS(context.Background(), tunnelID, []string{tc.hostname}); err != nil {
				t.Fatalf("SetDNS: %v", err)
			}

			var gotPost, gotPatch bool
			for _, req := range *requests {
				switch req.Method {
				case http.MethodPost:
					gotPost = true
					assertCloudflareDNSBody(t, req, tc.hostname, wantContent)
				case http.MethodPatch:
					gotPatch = true
					assertCloudflareDNSBody(t, req, tc.hostname, wantContent)
				}
			}
			if gotPost != tc.wantPost {
				t.Errorf("POST sent = %v, want %v", gotPost, tc.wantPost)
			}
			if gotPatch != tc.wantPatch {
				t.Errorf("PATCH sent = %v, want %v", gotPatch, tc.wantPatch)
			}
		})
	}
}

// assertCloudflareDNSBody checks a SetDNS write -- a POST or a PATCH -- names
// the hostname and points a proxied CNAME at content.
func assertCloudflareDNSBody(t *testing.T, req cloudflareRequest, hostname, content string) {
	t.Helper()
	var body struct {
		Type    string `json:"type"`
		Name    string `json:"name"`
		Content string `json:"content"`
		Proxied bool   `json:"proxied"`
	}
	req.decode(t, &body)
	if body.Type != "CNAME" || body.Name != hostname || body.Content != content || !body.Proxied {
		t.Errorf("DNS write body = %+v, want type=CNAME name=%s content=%s proxied=true", body, hostname, content)
	}
}

// TestCloudflareDeleteDNS covers DeleteDNS's two outcomes: a hostname with a
// record, which it removes, and one with none, which it leaves alone.
func TestCloudflareDeleteDNS(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		hostname   string
		wantDelete bool
	}{
		{name: "deletes the record it finds", hostname: "old.example.com", wantDelete: true},
		{name: "does nothing for a hostname with no record", hostname: "missing.example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
			if err := provider.DeleteDNS(context.Background(), []string{tc.hostname}); err != nil {
				t.Fatalf("DeleteDNS: %v", err)
			}

			var gotDelete bool
			for _, req := range *requests {
				if req.Method == http.MethodDelete {
					gotDelete = true
					if !strings.HasPrefix(req.Path, "/zones/zone1/dns_records/") {
						t.Errorf("DELETE path = %q, want a record under /zones/zone1/dns_records/", req.Path)
					}
				}
			}
			if gotDelete != tc.wantDelete {
				t.Errorf("DELETE sent = %v, want %v", gotDelete, tc.wantDelete)
			}
		})
	}
}

func TestCloudflareDeleteTunnel(t *testing.T) {
	t.Parallel()
	provider, requests := cloudflareFixture(t, cloudflareCreds("test-token"))
	if err := provider.DeleteTunnel(context.Background(), "tunnel-1"); err != nil {
		t.Fatalf("DeleteTunnel: %v", err)
	}

	if len(*requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(*requests))
	}
	req := (*requests)[0]
	if req.Method != http.MethodDelete || req.Path != "/accounts/acct1/cfd_tunnel/tunnel-1" {
		t.Errorf("request = %s %s, want DELETE /accounts/acct1/cfd_tunnel/tunnel-1", req.Method, req.Path)
	}
}

// TestCloudflareErrors covers the shapes a Cloudflare failure takes,
// all through TunnelToken since it is the simplest call that reads a result:
// a 4xx whose body carries Cloudflare's own error shape, a 200 whose body
// still says success:false, and an answer that is not JSON at all, not the
// result the call documents, or an empty one. Every one
// must become a *tunnel.Error and never a raw decode failure, since a
// caller reading a provider failure should never have to guess whether it
// understood one.
func TestCloudflareErrors(t *testing.T) {
	t.Parallel()
	wantMessage := cloudflareFixtureErrorMessage(t, "cloudflare_error.json")

	cases := []struct {
		name       string
		id         string
		wantStatus int
		wantMsg    string
		unreadable bool
	}{
		{name: "a 4xx body in Cloudflare's error shape", id: "invalid", wantStatus: http.StatusForbidden, wantMsg: wantMessage},
		{name: "a 200 that says success false", id: "soft-fail", wantStatus: http.StatusOK, wantMsg: wantMessage},
		{name: "a body that is not JSON at all", id: "garbage", wantStatus: http.StatusOK,
			wantMsg: "cloudflare: unreadable response", unreadable: true},
		{name: "a result of another shape", id: "wrong-shape", wantStatus: http.StatusOK,
			wantMsg: "cloudflare: unreadable response", unreadable: true},
		{name: "an empty token", id: "no-token", wantStatus: http.StatusOK,
			wantMsg: "cloudflare: the tunnel has no token", unreadable: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider, _ := cloudflareFixture(t, cloudflareCreds("test-token"))
			_, err := provider.TunnelToken(context.Background(), tc.id)
			if err == nil {
				t.Fatal("TunnelToken: want an error")
			}
			var cerr *tunnel.Error
			if !errors.As(err, &cerr) {
				t.Fatalf("error is %T, want *tunnel.Error", err)
			}
			if cerr.Status != tc.wantStatus {
				t.Errorf("Status = %d, want %d", cerr.Status, tc.wantStatus)
			}
			if cerr.Message != tc.wantMsg {
				t.Errorf("Message = %q, want %q", cerr.Message, tc.wantMsg)
			}
			if cerr.Unreadable != tc.unreadable {
				t.Errorf("Unreadable = %v, want %v", cerr.Unreadable, tc.unreadable)
			}
		})
	}
}

// TestCloudflareCredentialsNeverLogged is the discipline CLAUDE.md's payments
// section keeps for a provider key, applied here to both credentials this
// package ever holds: the account token that authenticates every request,
// and the connector token a create answers with. [cloudflareClient.do] logs
// only a method and a path, and this drives a real create through a real
// slog logger to prove neither reaches it.
func TestCloudflareCredentialsNeverLogged(t *testing.T) {
	t.Parallel()
	const apiToken = "cf-api-token-should-never-leak"
	cfg := model.TunnelCredentialConfig{AccountID: "acct1", ZoneID: "zone1", APIToken: apiToken}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /accounts/{account}/cfd_tunnel", func(w http.ResponseWriter, r *http.Request) {
		checkCloudflareBearer(t, r, apiToken)
		writeCloudflareFixture(t, w, "cloudflare_create_with_token.json")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	provider := tunnel.NewCloudflare(srv.URL, cfg, srv.Client(), logger)

	got, err := provider.CreateTunnel(context.Background(), "with-token")
	if err != nil {
		t.Fatalf("CreateTunnel: %v", err)
	}
	if got.Token == "" {
		t.Fatal("CreateTunnel returned no connector token to check the log against")
	}

	out := buf.String()
	if out == "" {
		t.Fatal("nothing was logged; the debug line this test checks never ran")
	}
	if strings.Contains(out, apiToken) {
		t.Errorf("log output leaks the account token: %s", out)
	}
	if strings.Contains(out, got.Token) {
		t.Errorf("log output leaks the connector token: %s", out)
	}
}

// TestCloudflareEscapesPathSegments checks CLAUDE.md's rule that a unit or
// container name is rejected rather than sanitised extends the same care to
// a value this package puts in a URL path itself: an account id or a tunnel
// id with a "/" or a space in it must still resolve to that account or that
// tunnel rather than an extra path segment inside Cloudflare's own routing.
func TestCloudflareEscapesPathSegments(t *testing.T) {
	t.Parallel()
	const accountID = "acct/1 org"
	const tunnelID = "tun nel/42"

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		writeCloudflareFixture(t, w, "cloudflare_delete.json")
	}))
	t.Cleanup(srv.Close)

	cfg := model.TunnelCredentialConfig{AccountID: accountID, ZoneID: "zone1", APIToken: "test-token"}
	provider := tunnel.NewCloudflare(srv.URL, cfg, srv.Client(), nil)
	if err := provider.DeleteTunnel(context.Background(), tunnelID); err != nil {
		t.Fatalf("DeleteTunnel: %v", err)
	}

	want := "/accounts/" + url.PathEscape(accountID) + "/cfd_tunnel/" + url.PathEscape(tunnelID)
	if gotPath != want {
		t.Errorf("path on the wire = %q, want %q", gotPath, want)
	}
}

// checkCloudflareBearer asserts every request in this file authenticates the
// way [tunnel.cloudflareClient.do] promises: a bearer token and nothing
// else.
func checkCloudflareBearer(t *testing.T, r *http.Request, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+token {
		t.Errorf("Authorization = %q, want Bearer %s", got, token)
	}
}

// writeCloudflareFixture serves one testdata file as the response body.
func writeCloudflareFixture(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// cloudflareFixtureString reads a fixture whose result is a bare JSON
// string, the shape [tunnel.cloudflareClient.TunnelToken] reads.
func cloudflareFixtureString(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var env struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	return env.Result
}

// cloudflareFixtureErrorMessage reads the one error message out of a fixture
// shaped like Cloudflare's own error envelope.
func cloudflareFixtureErrorMessage(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var env struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	if len(env.Errors) == 0 {
		t.Fatalf("fixture %s carries no error", name)
	}
	return env.Errors[0].Message
}
