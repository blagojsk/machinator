package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// registryTestPassword is the password every request body below carries,
// distinct enough from an ordinary word that a test asserting its absence
// from a response is not fooled by a coincidental match.
const registryTestPassword = "s3cr3t-registry-pw"

// registryBody is the create request every test below sends, varied only by
// name: a server, a username and a password that satisfies
// [model.RegistryCredential.Valid].
func registryBody(name string) map[string]string {
	return map[string]string{
		"name": name, "server": "registry.example.com", "username": "svc-deploy", "password": registryTestPassword,
	}
}

// TestRegistriesListIsNeverNull checks the same promise every list endpoint
// makes: empty is [], a created registry shows up afterwards, and the
// password is nowhere in the raw response.
func TestRegistriesListIsNeverNull(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	empty := body(t, h.do("GET", "/api/registries", h.readToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("registries before any = %s, want []", empty)
	}

	created := decode[model.Registry](t, h.do("POST", "/api/registries", h.actToken, registryBody("docker-hub")))

	raw := body(t, h.do("GET", "/api/registries", h.readToken, nil))
	if strings.Contains(raw, registryTestPassword) {
		t.Errorf("the listing carries the password: %s", raw)
	}
	var list []model.Registry
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want [%q]", list, created.ID)
	}
}

// TestCreateRegistryViaAPI checks the 201 and the record every reader sees:
// the server and the username, and the password nowhere in the raw response.
func TestCreateRegistryViaAPI(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	resp := h.do("POST", "/api/registries", h.actToken, registryBody("docker-hub"))
	raw := body(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, raw)
	}
	var created model.Registry
	if err := json.Unmarshal([]byte(raw), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.Server != "registry.example.com" || created.Username != "svc-deploy" {
		t.Errorf("created = %+v", created)
	}
	if strings.Contains(raw, registryTestPassword) {
		t.Errorf("the raw response carries the password: %s", raw)
	}
}

// TestRegistryScopeRequiresAct checks that create is refused for a read-only
// token with the same 403 every act endpoint refuses with.
func TestRegistryScopeRequiresAct(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	resp := h.do("POST", "/api/registries", h.readToken, registryBody("docker-hub"))
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "forbidden: act scope required" {
		t.Errorf("error = %q, want %q", msg, "forbidden: act scope required")
	}
}

// TestCreateRegistryInvalidServer checks that a server carrying a scheme is
// refused before anything is stored.
func TestCreateRegistryInvalidServer(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	reqBody := registryBody("docker-hub")
	reqBody["server"] = "https://registry.example.com/"
	resp := h.do("POST", "/api/registries", h.actToken, reqBody)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
}

// TestDeleteRegistry checks the 204 on an unused registry, the 404 for
// deleting the same registry twice, and the 400 while an application still
// reaches an image with it.
func TestDeleteRegistry(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	unused := decode[model.Registry](t, h.do("POST", "/api/registries", h.actToken, registryBody("unused")))
	delResp := h.do("DELETE", "/api/registries/"+unused.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", delResp.StatusCode, http.StatusNoContent, body(t, delResp))
	}
	delResp.Body.Close()

	deleteAgain := h.do("DELETE", "/api/registries/"+unused.ID, h.actToken, nil)
	defer deleteAgain.Body.Close()
	if deleteAgain.StatusCode != http.StatusNotFound {
		t.Errorf("delete again: status = %d, want %d", deleteAgain.StatusCode, http.StatusNotFound)
	}

	t.Run("refused while an application uses it", func(t *testing.T) {
		inUse := decode[model.Registry](t, h.do("POST", "/api/registries", h.actToken, registryBody("in-use")))
		project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "shop"}))
		env := decode[model.Environment](t,
			h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))
		appResp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
			"name":        "web",
			"kind":        "image",
			"source":      map[string]string{"kind": "image", "ref": "app:latest"},
			"registry_id": inUse.ID,
		})
		if appResp.StatusCode != http.StatusCreated {
			appBody := body(t, appResp)
			t.Fatalf("create application: status = %d, want %d, body = %s", appResp.StatusCode, http.StatusCreated, appBody)
		}
		appResp.Body.Close()

		blocked := h.do("DELETE", "/api/registries/"+inUse.ID, h.actToken, nil)
		msg := errorMessage(t, blocked)
		if blocked.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, message = %q", blocked.StatusCode, http.StatusBadRequest, msg)
		}
	})
}

// TestRegistryNotFoundAcrossOrganizations is the tenancy wall from the
// client's side, for the one endpoint a registry is named by id in: an act
// token from one organization deleting a registry that belongs to another
// gets 404, never 403 -- the door that already let the token through on
// scope is not what tells it a row is there.
func TestRegistryNotFoundAcrossOrganizations(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	theirs, err := h.st.Org(h.bOrgID).AddRegistry(context.Background(), "theirs", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-deploy", Password: registryTestPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry (other org): %v", err)
	}

	resp := h.do("DELETE", "/api/registries/"+theirs.ID, h.actToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
}

// TestApplicationRegistryFields checks that registry_id and build_host_id
// round trip through both create and update.
func TestApplicationRegistryFields(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	first := decode[model.Registry](t, h.do("POST", "/api/registries", h.actToken, registryBody("first")))
	second := decode[model.Registry](t, h.do("POST", "/api/registries", h.actToken, registryBody("second")))
	builder, _, err := h.org.AddHost(context.Background(), "builder-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "shop"}))
	env := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))

	createResp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
		"name":          "web",
		"kind":          "image",
		"source":        map[string]string{"kind": "image", "ref": "app:latest"},
		"registry_id":   first.ID,
		"build_host_id": builder.ID,
	})
	if createResp.StatusCode != http.StatusCreated {
		createBody := body(t, createResp)
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, createBody)
	}
	app := decode[model.Application](t, createResp)
	if app.RegistryID != first.ID {
		t.Errorf("registry_id = %q, want %q", app.RegistryID, first.ID)
	}
	if app.BuildHostID != builder.ID {
		t.Errorf("build_host_id = %q, want %q", app.BuildHostID, builder.ID)
	}

	putResp := h.do("PUT", applicationsPath(project.ID, env.ID)+"/"+app.ID, h.actToken, map[string]any{
		"name":          "web",
		"kind":          "image",
		"source":        map[string]string{"kind": "image", "ref": "app:latest"},
		"registry_id":   second.ID,
		"build_host_id": builder.ID,
	})
	if putResp.StatusCode != http.StatusOK {
		putBody := body(t, putResp)
		t.Fatalf("update: status = %d, want %d, body = %s", putResp.StatusCode, http.StatusOK, putBody)
	}
	updated := decode[model.Application](t, putResp)
	if updated.RegistryID != second.ID {
		t.Errorf("updated registry_id = %q, want %q", updated.RegistryID, second.ID)
	}
	if updated.BuildHostID != builder.ID {
		t.Errorf("updated build_host_id = %q, want %q", updated.BuildHostID, builder.ID)
	}
}

// TestCreateApplicationBuildHostNeedsRegistry checks that a build host named
// with no registry -- an image built on one machine with nowhere to push it
// -- is refused with 400 rather than stored.
func TestCreateApplicationBuildHostNeedsRegistry(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	builder, _, err := h.org.AddHost(context.Background(), "builder-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "shop"}))
	env := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))

	resp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
		"name":          "web",
		"kind":          "image",
		"source":        map[string]string{"kind": "image", "ref": "app:latest"},
		"build_host_id": builder.ID,
	})
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
}
