package oauth_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Main(m)) }

const issuer = "https://hub.example.com"

type fixture struct {
	svc    *hub.Service
	st     *store.Store
	orgID  string
	server *httptest.Server
}

func newFixture(t *testing.T, issuerURL string, tune ...func(*hub.Config)) *fixture {
	t.Helper()
	st, orgID, _ := storetest.OrgFixture(t)
	cfg := hub.Config{PublicURL: issuerURL, OAuthResource: strings.TrimRight(issuerURL, "/") + "/mcp"}
	for _, fn := range tune {
		fn(&cfg)
	}
	svc := hub.New(st, cfg, nil)
	h := oauth.Handler(svc, issuerURL, nil, netaccess.NewRateLimiter(10, 15*time.Minute), nil)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &fixture{svc: svc, st: st, orgID: orgID, server: srv}
}

func (f *fixture) get(t *testing.T, path string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(f.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func (f *fixture) post(t *testing.T, path, contentType, body string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Post(f.server.URL+path, contentType, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func TestMetadataDocuments(t *testing.T) {
	for _, given := range []string{issuer, issuer + "/"} {
		f := newFixture(t, given)
		wantResource := oauthex.ProtectedResourceMetadata{
			Resource: issuer + "/mcp", AuthorizationServers: []string{issuer}, ScopesSupported: []string{"read", "act"},
		}
		wantServer := oauthex.AuthServerMeta{
			Issuer: issuer, AuthorizationEndpoint: issuer + "/oauth/authorize", TokenEndpoint: issuer + "/oauth/token",
			RegistrationEndpoint: issuer + "/oauth/register", ScopesSupported: []string{"read", "act"},
			ResponseTypesSupported: []string{"code"}, GrantTypesSupported: []string{"authorization_code", "refresh_token"},
			TokenEndpointAuthMethodsSupported: []string{"none"}, CodeChallengeMethodsSupported: []string{"S256"},
		}
		tests := []struct {
			name string
			path string
			want any
			into func() any
		}{
			{"resource", "/.well-known/oauth-protected-resource", wantResource,
				func() any { return new(oauthex.ProtectedResourceMetadata) }},
			{"resource for /mcp", "/.well-known/oauth-protected-resource/mcp", wantResource,
				func() any { return new(oauthex.ProtectedResourceMetadata) }},
			{"authorization server", "/.well-known/oauth-authorization-server", wantServer,
				func() any { return new(oauthex.AuthServerMeta) }},
		}
		for _, tt := range tests {
			t.Run(tt.name+" for "+given, func(t *testing.T) {
				resp, body := f.get(t, tt.path)
				if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
				}
				got := tt.into()
				if err := json.Unmarshal(body, got); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(reflect.ValueOf(got).Elem().Interface(), tt.want) {
					t.Errorf("document = %+v, want %+v", got, tt.want)
				}
				if strings.Contains(string(body), issuer+"//") || strings.Contains(string(body), issuer+"/\"") {
					t.Errorf("a trailing slash leaked into %s", body)
				}
				_, again := f.get(t, tt.path)
				if !bytes.Equal(body, again) {
					t.Error("two requests answered different bytes")
				}
			})
		}
		t.Run("both resource paths answer the same bytes for "+given, func(t *testing.T) {
			_, a := f.get(t, "/.well-known/oauth-protected-resource")
			_, b := f.get(t, "/.well-known/oauth-protected-resource/mcp")
			if !bytes.Equal(a, b) {
				t.Error("the two paths differ")
			}
		})
	}
	if got, want := oauth.ResourceMetadataURL(issuer+"/"), issuer+"/.well-known/oauth-protected-resource/mcp"; got != want {
		t.Errorf("ResourceMetadataURL = %q, want %q", got, want)
	}
}

func TestRegister(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", 512-len("https://example.com/"))
	tests := []struct {
		name     string
		body     string
		wantCode int
		wantErr  string
	}{
		{"one https uri", `{"redirect_uris":["https://example.com/cb"],"client_name":"Assistant"}`, 201, ""},
		{"loopback 127.0.0.1", `{"redirect_uris":["http://127.0.0.1:7777/cb"]}`, 201, ""},
		{"loopback ::1", `{"redirect_uris":["http://[::1]:7777/cb"]}`, 201, ""},
		{"loopback localhost with no port", `{"redirect_uris":["http://localhost/cb"]}`, 201, ""},
		{"512 characters", `{"redirect_uris":["` + long + `"]}`, 201, ""},
		{"http to a stranger", `{"redirect_uris":["http://example.com/cb"]}`, 400, "invalid_redirect_uri"},
		{"a host that begins like localhost", `{"redirect_uris":["http://localhost.evil.example/cb"]}`, 400, "invalid_redirect_uri"},
		{"a host that begins like 127.0.0.1", `{"redirect_uris":["http://127.0.0.1.evil.example/cb"]}`, 400, "invalid_redirect_uri"},
		{"userinfo spoofing localhost", `{"redirect_uris":["http://localhost@evil.example/cb"]}`, 400, "invalid_redirect_uri"},
		{"userinfo on https", `{"redirect_uris":["https://user@example.com/cb"]}`, 400, "invalid_redirect_uri"},
		{"an upper-case look-alike", `{"redirect_uris":["http://LOCALHOST.evil.example/cb"]}`, 400, "invalid_redirect_uri"},
		{"no host", `{"redirect_uris":["https:///cb"]}`, 400, "invalid_redirect_uri"},
		{"relative", `{"redirect_uris":["/cb"]}`, 400, "invalid_redirect_uri"},
		{"fragment", `{"redirect_uris":["https://example.com/cb#x"]}`, 400, "invalid_redirect_uri"},
		{"513 characters", `{"redirect_uris":["` + long + `b"]}`, 400, "invalid_redirect_uri"},
		{"none", `{"client_name":"x"}`, 400, "invalid_redirect_uri"},
		{"eleven", `{"redirect_uris":[` + strings.TrimSuffix(strings.Repeat(`"https://example.com/cb",`, 11), ",") + `]}`,
			400, "invalid_client_metadata"},
		{"17 KiB", `{"client_name":"` + strings.Repeat("a", 17<<10) + `","redirect_uris":["https://example.com/cb"]}`,
			400, "invalid_client_metadata"},
		{"not json", `nope`, 400, "invalid_client_metadata"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, issuer)
			resp, body := f.post(t, "/oauth/register", "application/json", tt.body)
			if resp.StatusCode != tt.wantCode {
				t.Fatalf("status = %d, want %d: %.200s", resp.StatusCode, tt.wantCode, body)
			}
			n, err := f.st.OAuthClientCount(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" {
				var e map[string]string
				if err := json.Unmarshal(body, &e); err != nil || e["error"] != tt.wantErr {
					t.Errorf("body = %s, want error %q", body, tt.wantErr)
				}
				if n != 0 {
					t.Errorf("%d clients stored by a refused registration", n)
				}
				return
			}
			var got map[string]any
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if _, has := got["client_secret"]; has {
				t.Error("the answer carries a client_secret")
			}
			if got["client_id"] == "" || got["token_endpoint_auth_method"] != "none" || n != 1 {
				t.Errorf("answer = %v, clients = %d", got, n)
			}
		})
	}

	t.Run("a name of 200 characters with a newline is stored as 64 clean ones", func(t *testing.T) {
		f := newFixture(t, issuer)
		name := strings.Repeat("a", 30) + "\n" + strings.Repeat("b", 170)
		payload, _ := json.Marshal(map[string]any{"redirect_uris": []string{"https://example.com/cb"}, "client_name": name})
		resp, body := f.post(t, "/oauth/register", "application/json", string(payload))
		if resp.StatusCode != 201 {
			t.Fatalf("status = %d: %s", resp.StatusCode, body)
		}
		var got struct {
			ID string `json:"client_id"`
		}
		_ = json.Unmarshal(body, &got)
		c, err := f.st.OAuthClient(t.Context(), got.ID)
		if err != nil || c.Name != strings.Repeat("a", 30)+strings.Repeat("b", 34) {
			t.Errorf("stored name = %q, %v", c.Name, err)
		}
	})
	t.Run("the eleventh request from one address is 429", func(t *testing.T) {
		f := newFixture(t, issuer)
		for i := 1; i <= 11; i++ {
			resp, _ := f.post(t, "/oauth/register", "application/json", `{"redirect_uris":["https://example.com/cb"]}`)
			want := 201
			if i == 11 {
				want = 429
			}
			if resp.StatusCode != want {
				t.Fatalf("request %d: status = %d, want %d", i, resp.StatusCode, want)
			}
		}
	})
}

func TestRegisterAtTheCap(t *testing.T) {
	f := newFixture(t, issuer, func(c *hub.Config) { c.MaxOAuthClients = 2 })
	for i, want := range []int{201, 201, 503} {
		resp, body := f.post(t, "/oauth/register", "application/json", `{"redirect_uris":["https://example.com/cb"]}`)
		if resp.StatusCode != want {
			t.Fatalf("registration %d: status = %d, want %d: %s", i+1, resp.StatusCode, want, body)
		}
	}
	if n, _ := f.st.OAuthClientCount(t.Context()); n != 2 {
		t.Errorf("%d clients stored, want 2", n)
	}
}
