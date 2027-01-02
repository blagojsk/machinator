package api

import (
	"net/http"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

// TestTokensIgnoreTheTwoFactorRequirement: with the hub-wide requirement on and
// no second factor enrolled by anyone, an API token and a host token answer
// exactly as they do with it off.
func TestTokensIgnoreTheTwoFactorRequirement(t *testing.T) {
	for _, require := range []bool{false, true} {
		name := "requirement off"
		if require {
			name = "requirement on"
		}
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t, func(c *hub.Config) { c.RequireTwoFactor = require })
			h.report(t) // a host token's report; it fails the test unless answered 200
			tests := []struct {
				name, method, path, bearer string
				want                       int
			}{
				{"an API token lists hosts", "GET", "/api/hosts", h.readToken, http.StatusOK},
				{"an act token lists hosts", "GET", "/api/hosts", h.actToken, http.StatusOK},
				{"a host token polls for commands", "GET", "/api/agent/commands?wait=0", h.hostSecret, http.StatusOK},
				{"a host token does not open the API", "GET", "/api/hosts", h.hostSecret, http.StatusUnauthorized},
				{"no token is still refused", "GET", "/api/hosts", "", http.StatusUnauthorized},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					resp := h.do(tt.method, tt.path, tt.bearer, nil)
					defer resp.Body.Close()
					if resp.StatusCode != tt.want {
						t.Errorf("%s %s = %d, want %d", tt.method, tt.path, resp.StatusCode, tt.want)
					}
				})
			}
		})
	}
}
