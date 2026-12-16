package api

import (
	"bytes"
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

// doHook posts rawBody to the deploy webhook with signature in
// X-Hub-Signature-256, and no Authorization header at all -- the endpoint's
// credential is the signature over the body, never a bearer token.
func (h *testHub) doHook(applicationID, signature string, rawBody []byte) *http.Response {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.server.URL+"/api/hooks/"+applicationID, bytes.NewReader(rawBody))
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("POST hook: %v", err)
	}
	return resp
}

// TestDeployApplication checks the 202 contract: one queued row per host,
// sharing a number, naming the token as actor -- and that the shape carries
// every key model.Deployment promises, decoded both as the typed struct and
// as a plain map, since a key it gains is never one it may lose.
func TestDeployApplication(t *testing.T) {
	h := newDeployTestHub(t)
	ctx := context.Background()
	host2, _, err := h.org.AddHost(ctx, "web-2")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	_, _, app := h.createApp(t, "shop", []string{h.host.Name, host2.Name})

	resp := h.do("POST", appPath(app, "/deploy"), h.actToken, nil)
	raw := body(t, resp)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("deploy: status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, raw)
	}

	var rows []model.Deployment
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if len(rows) != 2 {
		t.Fatalf("deploy returned %d rows, want one per host: %s", len(rows), raw)
	}
	for _, d := range rows {
		if d.Status != model.DeploymentQueued {
			t.Errorf("status = %q, want %q", d.Status, model.DeploymentQueued)
		}
		if d.Number != rows[0].Number {
			t.Errorf("numbers = %d and %d, want one shared", rows[0].Number, d.Number)
		}
		if d.Kind != model.DeployKind {
			t.Errorf("kind = %q, want %q", d.Kind, model.DeployKind)
		}
		if d.Actor != "actor" {
			t.Errorf("actor = %q, want the token's own name", d.Actor)
		}
		if d.ApplicationID != app.ID {
			t.Errorf("application_id = %q, want %q", d.ApplicationID, app.ID)
		}
	}

	var maps []map[string]any
	if err := json.Unmarshal([]byte(raw), &maps); err != nil {
		t.Fatalf("unmarshal into maps: %v", err)
	}
	for _, key := range []string{"image_set", "log", "commit", "rollback_of"} {
		if _, ok := maps[0][key]; !ok {
			t.Errorf("deploy response is missing key %q: %v", key, maps[0])
		}
	}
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

// TestDeployApplicationNoHosts checks that an application on no hosts
// refuses with 400 and ErrNoHosts' own sentence, not a 500 or a silent
// no-op.
func TestDeployApplicationNoHosts(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", nil)

	resp := h.do("POST", appPath(app, "/deploy"), h.actToken, nil)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
	if !strings.Contains(msg, hub.ErrNoHosts.Error()) {
		t.Errorf("error = %q, want it to contain %q", msg, hub.ErrNoHosts.Error())
	}
}

// TestRollbackNothingToRollBackTo checks the 400 refusal for an application
// that has never deployed, and that leaving the body out entirely -- rather
// than sending {} -- never reaches decodeJSON as a failure: rollbackApplication
// only decodes when the request carries a body at all.
func TestRollbackNothingToRollBackTo(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	resp := h.do("POST", appPath(app, "/rollback"), h.actToken, nil)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
	if !strings.Contains(msg, hub.ErrNothingToRollBackTo.Error()) {
		t.Errorf("error = %q, want it to contain %q", msg, hub.ErrNothingToRollBackTo.Error())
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

	deployResp := h.do("POST", appPath(app, "/deploy"), h.actToken, nil)
	queuedRaw := body(t, deployResp)
	if deployResp.StatusCode != http.StatusAccepted {
		t.Fatalf("deploy: status = %d, body = %s", deployResp.StatusCode, queuedRaw)
	}
	var queued []model.Deployment
	if err := json.Unmarshal([]byte(queuedRaw), &queued); err != nil {
		t.Fatalf("unmarshal: %v", err)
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

	deployResp := h.do("POST", appPath(app, "/deploy"), h.actToken, nil)
	raw := body(t, deployResp)
	if deployResp.StatusCode != http.StatusAccepted {
		t.Fatalf("deploy: status = %d, body = %s", deployResp.StatusCode, raw)
	}
	var rows []model.Deployment
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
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

// TestCreateHook checks the hook response's shape, that rotating it answers
// with a different secret each time, and that a read-only token is refused.
func TestCreateHook(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	resp := h.do("POST", appPath(app, "/hook"), h.actToken, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create hook: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	first := decode[hookResponse](t, resp)
	if first.ApplicationID != app.ID {
		t.Errorf("application_id = %q, want %q", first.ApplicationID, app.ID)
	}
	if first.Path != "/api/hooks/"+app.ID {
		t.Errorf("path = %q, want %q", first.Path, "/api/hooks/"+app.ID)
	}
	if first.Secret == "" {
		t.Error("secret is empty")
	}

	second := decode[hookResponse](t, h.do("POST", appPath(app, "/hook"), h.actToken, nil))
	if second.Secret == first.Secret {
		t.Error("rotating the hook returned the same secret")
	}

	forbidden := h.do("POST", appPath(app, "/hook"), h.readToken, nil)
	msg := errorMessage(t, forbidden)
	if forbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("read token: status = %d, want %d, message = %q", forbidden.StatusCode, http.StatusForbidden, msg)
	}
}

// TestDeployHook drives POST /api/hooks/{application_id}, which carries no
// Authorization header at all: a correct signature deploys, and every way a
// signature can fail to hold -- the wrong secret, none at all, malformed
// hex, an unknown application, or the right signature over a body that was
// altered afterward -- answers 404, never revealing which of those it was.
func TestDeployHook(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	secret := decode[hookResponse](t, h.do("POST", appPath(app, "/hook"), h.actToken, nil)).Secret
	rawBody := []byte(`{"ref":"refs/heads/main"}`)

	t.Run("a correct signature deploys", func(t *testing.T) {
		resp := h.doHook(app.ID, hookSign(secret, rawBody), rawBody)
		raw := body(t, resp)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, raw)
		}
		var rows []model.Deployment
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(rows) != 1 || rows[0].Actor != hub.HookActor {
			t.Fatalf("rows = %+v, want one row whose actor is %q", rows, hub.HookActor)
		}
	})

	tests := []struct {
		name          string
		applicationID string
		signature     string
	}{
		{"a signature under the wrong secret", app.ID, hookSign("another secret", rawBody)},
		{"no signature header at all", app.ID, ""},
		{"a signature that is not hex", app.ID, "sha256=zz"},
		{"an application nobody holds", "00000000", hookSign(secret, rawBody)},
		{"the right signature over a different body", app.ID, hookSign(secret, []byte(`{"ref":"refs/heads/other"}`))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.doHook(tt.applicationID, tt.signature, rawBody)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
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
