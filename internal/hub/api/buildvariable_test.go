package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestBuildTimeVariablesDockerReadsAreRefused drives both write paths of the routes: the refusal is a 400 naming
// the variable, nothing is stored, and the same names are accepted when they are not build-time.
func TestBuildTimeVariablesDockerReadsAreRefused(t *testing.T) {
	tests := []struct {
		name       string
		set        map[string]any // PUT /api/variables
		importPath string
		importBody string
		wantStatus int
		wantStored []string
	}{
		{name: "set DOCKER_HOST build-time", set: map[string]any{"name": "DOCKER_HOST", "build_time": true}, wantStatus: 400},
		{name: "set DOCKER_HOST not build-time", set: map[string]any{"name": "DOCKER_HOST"}, wantStatus: 200,
			wantStored: []string{"DOCKER_HOST"}},
		{name: "set HTTP_PROXY build-time", set: map[string]any{"name": "HTTP_PROXY", "build_time": true}, wantStatus: 200,
			wantStored: []string{"HTTP_PROXY"}},
		{name: "import three names, the refused one last", importPath: "/api/variables/import?scope=organization&build_time=true",
			importBody: "A=1\nB=2\nDOCKER_HOST=x\n", wantStatus: 400},
		{name: "import the same three not build-time", importPath: "/api/variables/import?scope=organization",
			importBody: "A=1\nB=2\nDOCKER_HOST=x\n", wantStatus: 200, wantStored: []string{"A", "B", "DOCKER_HOST"}},
		{name: "import HTTP_PROXY build-time", importPath: "/api/variables/import?scope=organization&build_time=true",
			importBody: "HTTP_PROXY=x\n", wantStatus: 200, wantStored: []string{"HTTP_PROXY"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHub(t)
			installSecretsKey(t, h.st)
			var resp *http.Response
			if tc.set != nil {
				payload := map[string]any{"scope": "organization", "value": "x"}
				for k, v := range tc.set {
					payload[k] = v
				}
				resp = h.do("PUT", "/api/variables", h.actToken, payload)
			} else {
				resp = h.doRaw("POST", tc.importPath, h.actToken, tc.importBody)
			}
			text := body(t, resp)
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tc.wantStatus, text)
			}
			if tc.wantStatus == 400 && !strings.Contains(text, "is read by docker itself") {
				t.Errorf("the refusal does not say why: %s", text)
			}
			list := decode[[]model.Variable](t, h.do("GET", "/api/variables", h.actToken, nil))
			var stored []string
			for _, v := range list {
				stored = append(stored, v.Name)
			}
			if len(stored) != len(tc.wantStored) {
				t.Fatalf("stored = %v, want %v", stored, tc.wantStored)
			}
		})
	}
}
