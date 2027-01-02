package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// newDeployTestHub is newTestHub with a short DeployTimeout and a secrets
// key installed: resolving an application's variables is the read every
// deploy makes, and without a key that read turns into a 500 no deploy test
// wants to see. No agent answers a command in these tests -- a deploy
// answers 202 with its queued rows before anything is sent to a host -- so
// the timeout only bounds how long the detached dispatch goroutine runs
// after a test has already made its assertions.
func newDeployTestHub(t *testing.T) *testHub {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)
	installSecretsKey(t, st)

	svc := hub.New(st, hub.Config{
		CommandTimeout: 300 * time.Millisecond,
		DeployTimeout:  2 * time.Second,
	}, nil)

	ctx := context.Background()
	host, hostSecret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	_, readSecret, err := org.CreateToken(ctx, "reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(reader): %v", err)
	}
	_, actSecret, err := org.CreateToken(ctx, "actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(actor): %v", err)
	}

	server := httptest.NewServer(New(svc, testVersion, nil))
	t.Cleanup(server.Close)

	return &testHub{
		t: t, server: server, st: st, svc: svc, org: org,
		orgID: orgID, host: host, hostSecret: hostSecret,
		readToken: readSecret, actToken: actSecret,
	}
}

// appPath is the path every deploy endpoint shares up to the application,
// with suffix appended: "/deploy", "/rollback", "/deployments" or "/hook".
func appPath(app model.Application, suffix string) string {
	return "/api/projects/" + app.ProjectID + "/environments/" + app.EnvironmentID + "/applications/" + app.ID + suffix
}

// hookSign is the signature a git host sends: "sha256=" and the hex
// HMAC-SHA256 of body under secret.
func hookSign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// TestDeployApplicationForbidden checks that a read-only token is refused
// with the same 403 every act endpoint refuses with.
func TestDeployApplicationForbidden(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	resp := h.do("POST", appPath(app, "/deploy"), h.readToken, nil)
	msg := errorMessage(t, resp) // reads and closes the body
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "forbidden: act scope required" {
		t.Errorf("error = %q, want %q", msg, "forbidden: act scope required")
	}
}

// TestListDeployments checks that an application with nothing queued lists
// as [] rather than null, that a deploy's rows show up in the same list,
// and that a listing never carries a log.
func TestListDeployments(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	empty := body(t, h.do("GET", appPath(app, "/deployments"), h.readToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("deployments before a deploy = %s, want []", empty)
	}

	queued, err := h.org.AddDeployments(t.Context(),
		model.Deployment{ApplicationID: app.ID, Kind: model.DeployKind, Actor: "actor"}, app.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}

	listRaw := body(t, h.do("GET", appPath(app, "/deployments"), h.readToken, nil))
	var rows []model.Deployment
	if err := json.Unmarshal([]byte(listRaw), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != len(queued) {
		t.Fatalf("deployments = %+v, want %d row(s)", rows, len(queued))
	}
	for _, d := range rows {
		if d.Log != "" {
			t.Errorf("a listed deployment carries a log: %q", d.Log)
		}
	}
}

// TestGetDeployment checks GET /api/deployments/{id}: the same id back for
// one this organization holds, 404 for an id nobody holds, and 404 -- never
// a peek at it -- for a deployment id from another organization.
func TestGetDeployment(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	rows, err := h.org.AddDeployments(t.Context(),
		model.Deployment{ApplicationID: app.ID, Kind: model.DeployKind, Actor: "actor"}, app.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}

	getResp := h.do("GET", "/api/deployments/"+rows[0].ID, h.readToken, nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d, want %d, body = %s", getResp.StatusCode, http.StatusOK, body(t, getResp))
	}
	got := decode[model.Deployment](t, getResp)
	if got.ID != rows[0].ID {
		t.Errorf("get = %+v, want id %q", got, rows[0].ID)
	}

	missing := h.do("GET", "/api/deployments/00000000", h.readToken, nil)
	defer missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Errorf("unknown id: status = %d, want %d", missing.StatusCode, http.StatusNotFound)
	}

	ctx := context.Background()
	otherOrg, err := h.st.AddOrganization(ctx, "other-org")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherStore := h.st.Org(otherOrg.ID)
	otherHost, _, err := otherStore.AddHost(ctx, "web-b")
	if err != nil {
		t.Fatalf("AddHost (other org): %v", err)
	}
	otherProject, err := otherStore.AddProject(ctx, "other-shop", "")
	if err != nil {
		t.Fatalf("AddProject (other org): %v", err)
	}
	otherEnv, err := otherStore.EnvironmentByName(ctx, otherProject.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName (other org): %v", err)
	}
	otherApp, err := otherStore.AddApplication(ctx, model.Application{
		ProjectID: otherProject.ID, EnvironmentID: otherEnv.ID, Name: "other-web",
		Kind: model.KindCompose, Source: model.SourceOf(model.KindCompose, "github.com/x/y"), Hosts: []string{otherHost.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication (other org): %v", err)
	}
	otherRows, err := otherStore.AddDeployments(ctx, model.Deployment{
		ApplicationID: otherApp.ID, Kind: model.DeployKind, Actor: "someone-else",
	}, otherApp.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments (other org): %v", err)
	}

	stranger := h.do("GET", "/api/deployments/"+otherRows[0].ID, h.actToken, nil)
	defer stranger.Body.Close()
	if stranger.StatusCode != http.StatusNotFound {
		t.Errorf("another organization's deployment: status = %d, want %d", stranger.StatusCode, http.StatusNotFound)
	}
}

// TestDeployRequiresAPIToken checks that a host's own secret -- the other
// credential /api/agent/* accepts -- does not also work here: the two doors
// are separate functions, and neither presents the other's token.
func TestDeployRequiresAPIToken(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	resp := h.do("POST", appPath(app, "/deploy"), h.hostSecret, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("host token: status = %d, want %d, body = %s", resp.StatusCode, http.StatusUnauthorized, body(t, resp))
	}
}
