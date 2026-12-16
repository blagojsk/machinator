package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
)

// rollbackRequest is the optional body of a rollback: which deployment to go
// back to. Left out, the hub picks the application's previous succeeded one.
type rollbackRequest struct {
	To string `json:"to" api:"optional"`
}

// deployRequest is the optional body of a deploy: which commit, branch or tag
// to bring up, instead of the application's own source ref.
type deployRequest struct {
	Ref string `json:"ref"`
}

// hookResponse is what creating or rotating a deploy hook answers with. The
// secret is in it once and never again, and the path is where the sender
// posts: the hub is behind a reverse proxy that owns the scheme and the
// host, so it names the path it serves and not a URL it would have to guess.
type hookResponse struct {
	ApplicationID string `json:"application_id"`
	Path          string `json:"path"`
	Secret        string `json:"secret"`
}

// deployApplication handles POST
// /api/projects/{project}/environments/{env}/applications/{app}/deploy. It
// answers 202 with the queued rows: the deploy has not run yet and this
// request will not wait for it.
func (a *api) deployApplication(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req deployRequest
	// The body is optional and has always been: a deploy of what the
	// application points at names nothing.
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "body: "+err.Error())
			return
		}
	}
	rows, err := a.svc.Deploy(r.Context(), principalFrom(r.Context()), app, req.Ref, "")
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeList(w, http.StatusAccepted, rows)
}

// rollbackApplication handles POST
// /api/projects/{project}/environments/{env}/applications/{app}/rollback.
func (a *api) rollbackApplication(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req rollbackRequest
	// The body is optional: no body at all means the previous succeeded
	// deployment, which is what a rollback usually means.
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "body: "+err.Error())
			return
		}
	}
	rows, err := a.svc.Rollback(r.Context(), principalFrom(r.Context()), app, req.To, "")
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeList(w, http.StatusAccepted, rows)
}

// listDeployments handles GET
// /api/projects/{project}/environments/{env}/applications/{app}/deployments.
// The rows carry no build log; GET /api/deployments/{id} is where one is
// read.
func (a *api) listDeployments(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	limit, err := parseIntParam(r, "limit", defaultLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := a.svc.Deployments(r.Context(), principalFrom(r.Context()), app.ID, limit)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, rows)
}

// getDeployment handles GET /api/deployments/{id}, the build log included.
// It is outside the projects hierarchy on purpose: a deployment id is what a
// deploy response hands back, and following it should not mean remembering
// which project and environment it came from.
func (a *api) getDeployment(w http.ResponseWriter, r *http.Request) {
	d, err := a.svc.Deployment(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// createHook handles POST
// /api/projects/{project}/environments/{env}/applications/{app}/hook: it
// rolls the secret the application's deploy webhook is signed with and
// returns it once. Calling it again rotates the secret, which retires the
// old one.
func (a *api) createHook(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	secret, err := a.svc.CreateHookSecret(r.Context(), principalFrom(r.Context()), app)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, hookResponse{
		ApplicationID: app.ID,
		Path:          HookPath + app.ID,
		Secret:        secret,
	})
}

// HookPath is where a deploy webhook posts. It is exported because three
// places have to agree on it and only one of them is this package: the route
// below, the mount that keeps it outside the API's own IP allowlist, and the
// line `mach app hook` prints for whoever configures the sender.
const HookPath = "/api/hooks/"

// deployHook handles POST /api/hooks/{application_id}. It carries no bearer
// token at all: the credential is the signature over the body, which is why
// this endpoint is registered outside the API's own allowlist, exactly as
// /api/agent/* is -- a git host pushes from wherever it runs.
//
// Every refusal is 404. An unknown application, one with no hook, a missing
// signature and a wrong one all answer the same, so this endpoint cannot be
// used to find out which applications a hub holds.
func (a *api) deployHook(w http.ResponseWriter, r *http.Request) {
	// The raw bytes, before any decoding: the signature is over exactly what
	// was sent, and re-encoding a parsed body would sign something else.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	rows, err := a.svc.HookDeploy(r.Context(), r.PathValue("application_id"),
		r.Header.Get(hub.HookSignatureHeader()), body)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusAccepted, rows)
}
