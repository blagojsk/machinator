package api

import (
	"net/http"
	"regexp"
	"testing"
)

// pathParamPattern matches one {param} segment of a route pattern.
var pathParamPattern = regexp.MustCompile(`\{[^}]+\}`)

// concretePath replaces every {param} segment in a route pattern with a
// literal value, the way a real request's path looks: the mux routes on
// shape, and a wrong-method check does not need the value to resolve to
// anything.
func concretePath(pattern string) string {
	return pathParamPattern.ReplaceAllString(pattern, "x")
}

// TestRouteTableMatchesMux is the table's own consistency check: every entry
// New registers answers something other than 404 to a method it does not
// serve -- the mux's own method-not-allowed, checked here for every row
// rather than the handful the rest of this package's tests happen to name --
// and a path the table does not name at all is a plain 404.
//
// PATCH is never one of the four methods any entry in the table uses, which
// is what makes it safe as "the wrong method" for every one of them without
// asking each row what its other methods are.
func TestRouteTableMatchesMux(t *testing.T) {
	h := newTestHub(t)
	a := &api{svc: h.svc, version: testVersion}

	entries := a.table()
	if len(entries) == 0 {
		t.Fatal("table() is empty")
	}
	for _, ep := range entries {
		t.Run(ep.Method+" "+ep.Pattern, func(t *testing.T) {
			path := concretePath(ep.Pattern)
			resp := h.do(http.MethodPatch, path, "", nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("PATCH %s: status = %d, want %d (method not allowed)",
					path, resp.StatusCode, http.StatusMethodNotAllowed)
			}
		})
	}

	resp := h.do(http.MethodGet, "/api/definitely-not-a-real-path", "", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
}
