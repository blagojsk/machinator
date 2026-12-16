package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// runtimeTaskBody is the smallest well-formed body createApplicationTask
// accepts, reused everywhere a test needs a task to exist and does not care
// what it runs.
func runtimeTaskBody(name string) map[string]any {
	return map[string]any{"name": name, "argv": []string{"/bin/true"}, "schedule": "every 15m"}
}

// TestApplicationSettingsRoundTrip checks that an application with no
// settings reads back an empty object, that a valid PUT answers with the
// settings it stored, and that a following GET reads back the same thing.
func TestApplicationSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "runtimesettings", []string{h.host.Name})

	emptyResp := h.do("GET", appPath(app, "/settings"), h.actToken, nil)
	if emptyResp.StatusCode != http.StatusOK {
		t.Fatalf("get before any settings: status = %d, want %d", emptyResp.StatusCode, http.StatusOK)
	}
	if raw := strings.TrimSpace(body(t, emptyResp)); raw != "{}" {
		t.Fatalf("get before any settings: body = %s, want {}", raw)
	}

	valid := map[string]any{
		"services": map[string]any{
			"web": map[string]any{
				"restart": "always",
				"cpus":    0.5,
				"ports":   []string{"8080:80"},
			},
		},
	}
	putResp := h.do("PUT", appPath(app, "/settings"), h.actToken, valid)
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("put: status = %d, want %d, body = %s", putResp.StatusCode, http.StatusOK, body(t, putResp))
	}
	updated := decode[model.RuntimeSettings](t, putResp)
	web, ok := updated.Services["web"]
	if !ok {
		t.Fatalf("services = %+v, want a web service", updated.Services)
	}
	if web.Restart != model.RestartAlways || web.CPUs != 0.5 || len(web.Ports) != 1 || web.Ports[0] != "8080:80" {
		t.Fatalf("web settings = %+v", web)
	}

	getResp := h.do("GET", appPath(app, "/settings"), h.actToken, nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("get after put: status = %d, want %d", getResp.StatusCode, http.StatusOK)
	}
	got := decode[model.RuntimeSettings](t, getResp)
	if !reflect.DeepEqual(got, updated) {
		t.Fatalf("get after put = %+v, want %+v", got, updated)
	}
}

// TestApplicationSettingsInvalid checks that each of the ways a setting
// cannot be rendered into a compose file is refused with 400 and an
// {"error": ...} body, never stored.
func TestApplicationSettingsInvalid(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "badruntimesettings", []string{h.host.Name})

	tests := []struct {
		name     string
		settings map[string]any
		wantErr  string
	}{
		{
			name:     "a port that does not parse",
			settings: map[string]any{"services": map[string]any{"web": map[string]any{"ports": []string{"nope"}}}},
			wantErr:  "nope",
		},
		{
			name:     "a volume with a relative source",
			settings: map[string]any{"services": map[string]any{"web": map[string]any{"volumes": []string{"rel/path:/data"}}}},
			wantErr:  "rel/path",
		},
		{
			name: "a healthcheck test that starts with CMD-SHELL",
			settings: map[string]any{"services": map[string]any{"web": map[string]any{
				"healthcheck": map[string]any{"test": []string{"CMD-SHELL", "curl -f http://localhost"}},
			}}},
			wantErr: "CMD-SHELL",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("PUT", appPath(app, "/settings"), h.actToken, tt.settings)
			msg := errorMessage(t, resp)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
			}
			if !strings.Contains(msg, tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", msg, tt.wantErr)
			}
		})
	}
}

// TestApplicationTasksLifecycle drives a task through creation, listing and
// deletion, and checks that an empty list is [] rather than null, that
// creation answers 201 with a generated id, and that deleting what is no
// longer there answers 404.
func TestApplicationTasksLifecycle(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "taskslifecycle", []string{h.host.Name})

	empty := body(t, h.do("GET", appPath(app, "/tasks"), h.actToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("tasks before any are added = %s, want []", empty)
	}

	createResp := h.do("POST", appPath(app, "/tasks"), h.actToken, runtimeTaskBody("backup"))
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, body(t, createResp))
	}
	created := decode[model.ApplicationTask](t, createResp)
	if created.ID == "" {
		t.Fatal("created task has no id")
	}
	if created.Name != "backup" || created.ApplicationID != app.ID || !created.Enabled {
		t.Fatalf("created = %+v", created)
	}

	list := decode[[]model.ApplicationTask](t, h.do("GET", appPath(app, "/tasks"), h.actToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("tasks = %+v, want one task with id %q", list, created.ID)
	}

	delResp := h.do("DELETE", appPath(app, "/tasks/"+created.ID), h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", delResp.StatusCode, http.StatusNoContent, body(t, delResp))
	}
	delResp.Body.Close()

	delAgain := h.do("DELETE", appPath(app, "/tasks/"+created.ID), h.actToken, nil)
	if delAgain.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", delAgain.StatusCode, http.StatusNotFound)
	}
	delAgain.Body.Close()
}

// TestApplicationTasksInvalid checks that a schedule nothing can parse and an
// argv with nothing to run are both refused with 400, before a row is ever
// written.
func TestApplicationTasksInvalid(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "badruntimetasks", []string{h.host.Name})

	tests := []struct {
		name string
		body map[string]any
	}{
		{"a schedule nothing can parse", map[string]any{"name": "job", "argv": []string{"/bin/true"}, "schedule": "whenever"}},
		{"an empty argv", map[string]any{"name": "job", "argv": []string{}, "schedule": "every 15m"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", appPath(app, "/tasks"), h.actToken, tt.body)
			msg := errorMessage(t, resp)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
			}
		})
	}
}

// TestRunApplicationTaskNoHosts checks that running a task of an application
// that names no hosts at all answers 400 with hub.ErrNoHosts' own sentence,
// the same refusal a deploy gets from the same cause.
func TestRunApplicationTaskNoHosts(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "runtasknohosts", nil)
	task := decode[model.ApplicationTask](t, h.do("POST", appPath(app, "/tasks"), h.actToken, runtimeTaskBody("job")))

	resp := h.do("POST", appPath(app, "/tasks/"+task.ID+"/run"), h.actToken, nil)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
	if !strings.Contains(msg, hub.ErrNoHosts.Error()) {
		t.Errorf("error = %q, want it to contain %q", msg, hub.ErrNoHosts.Error())
	}
}

// TestRunApplicationTaskOfflineHost checks that running a task of an
// application whose only host has never reported -- so it is not online --
// answers 503 with hub.ErrNoOnlineHost's own sentence: the request named a
// real application, and there is simply nowhere to run it yet.
func TestRunApplicationTaskOfflineHost(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "runtaskofflinehost", []string{h.host.Name})
	task := decode[model.ApplicationTask](t, h.do("POST", appPath(app, "/tasks"), h.actToken, runtimeTaskBody("job")))

	resp := h.do("POST", appPath(app, "/tasks/"+task.ID+"/run"), h.actToken, nil)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusServiceUnavailable, msg)
	}
	if !strings.Contains(msg, hub.ErrNoOnlineHost.Error()) {
		t.Errorf("error = %q, want it to contain %q", msg, hub.ErrNoOnlineHost.Error())
	}
}

// TestApplicationSettingsAndTasksScope checks that a read-only token is
// refused the same way every other act endpoint refuses one -- 403 with
// "forbidden: act scope required" -- on every write this file adds, and that
// both reads still answer 200.
func TestApplicationSettingsAndTasksScope(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	_, _, app := h.createApp(t, "runtimescope", []string{h.host.Name})
	task := decode[model.ApplicationTask](t, h.do("POST", appPath(app, "/tasks"), h.actToken, runtimeTaskBody("job")))

	tests := []struct {
		name          string
		method, path  string
		wantForbidden bool
	}{
		{"get settings", "GET", appPath(app, "/settings"), false},
		{"set settings", "PUT", appPath(app, "/settings"), true},
		{"list tasks", "GET", appPath(app, "/tasks"), false},
		{"create task", "POST", appPath(app, "/tasks"), true},
		{"delete task", "DELETE", appPath(app, "/tasks/"+task.ID), true},
		{"run task", "POST", appPath(app, "/tasks/"+task.ID+"/run"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, h.readToken, nil)
			if tt.wantForbidden {
				msg := errorMessage(t, resp) // reads and closes the body
				if resp.StatusCode != http.StatusForbidden {
					t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
				}
				if msg != "forbidden: act scope required" {
					t.Errorf("error = %q, want %q", msg, "forbidden: act scope required")
				}
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
			}
		})
	}
}

// TestApplicationSettingsAndTasksCrossOrganization checks the tenancy wall
// for every endpoint this file adds: a token of another organization naming
// this organization's project, environment and application answers 404 on
// all six, never 403 (which would confirm the application exists) and never
// 200.
func TestApplicationSettingsAndTasksCrossOrganization(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	ctx := context.Background()

	// bActSecret carries the other organization's own act scope; h.bReadToken
	// only ever carries read, so the four write endpoints below are exercised
	// with a token that could act, were this its own application.
	_, bActSecret, err := h.st.Org(h.bOrgID).CreateToken(ctx, "b-actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken (other org): %v", err)
	}

	_, _, app := h.createApp(t, "runtimecrossorg", []string{h.host.Name})
	task := decode[model.ApplicationTask](t, h.do("POST", appPath(app, "/tasks"), h.actToken, runtimeTaskBody("job")))

	tests := []struct {
		name         string
		method, path string
		bearer       string
	}{
		{"get settings", "GET", appPath(app, "/settings"), h.bReadToken},
		{"set settings", "PUT", appPath(app, "/settings"), bActSecret},
		{"list tasks", "GET", appPath(app, "/tasks"), h.bReadToken},
		{"create task", "POST", appPath(app, "/tasks"), bActSecret},
		{"delete task", "DELETE", appPath(app, "/tasks/"+task.ID), bActSecret},
		{"run task", "POST", appPath(app, "/tasks/"+task.ID+"/run"), bActSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, tt.bearer, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}
}
