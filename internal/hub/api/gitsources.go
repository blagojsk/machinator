package api

import (
	"io"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// gitSourceRequest is the body POST /api/git-sources decodes into. Which
// fields matter is decided by kind: a deploy key needs a name and nothing
// else, because the hub generates the key itself.
type gitSourceRequest struct {
	Name           string `json:"name" api:"required"`
	Kind           string `json:"kind" api:"required"`
	AppID          string `json:"app_id"`
	InstallationID string `json:"installation_id"`
	PrivateKey     string `json:"private_key"`
	WebhookSecret  string `json:"webhook_secret"`
}

// listGitSources handles GET /api/git-sources. A source's private half is not
// on the record at all, so there is nothing here to redact.
func (a *api) listGitSources(w http.ResponseWriter, r *http.Request) {
	sources, err := a.svc.ListGitSources(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, sources)
}

// createGitSource handles POST /api/git-sources. A deploy key's public line
// is in the response and stays readable afterwards -- it is what goes into
// the repository -- and the private half is never returned at all.
func (a *api) createGitSource(w http.ResponseWriter, r *http.Request) {
	var req gitSourceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	ctx := r.Context()
	principal := principalFrom(ctx)
	var (
		created model.GitSource
		err     error
	)
	switch model.GitSourceKind(req.Kind) {
	case model.DeployKeySource:
		created, err = a.svc.CreateDeployKeySource(ctx, principal, req.Name)
	case model.GitHubAppSource:
		created, err = a.svc.CreateGitHubAppSource(ctx, principal, req.Name,
			req.AppID, req.InstallationID, req.PrivateKey, req.WebhookSecret)
	default:
		writeError(w, http.StatusBadRequest, "kind: use deploy_key or github_app")
		return
	}
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// getGitSource handles GET /api/git-sources/{id}.
func (a *api) getGitSource(w http.ResponseWriter, r *http.Request) {
	src, err := a.svc.ResolveGitSource(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, src)
}

// deleteGitSource handles DELETE /api/git-sources/{id}, refusing while an
// application still clones with it.
func (a *api) deleteGitSource(w http.ResponseWriter, r *http.Request) {
	src, err := a.svc.ResolveGitSource(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	if err := a.svc.DeleteGitSource(r.Context(), principalFrom(r.Context()), src.ID); err != nil {
		a.writeRequestError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GitHubHookPath is where a GitHub App's push webhooks post, with the source
// id as the last segment. Like [HookPath] it is spelled here and read by the
// mount that keeps it outside the API's own IP allowlist.
const GitHubHookPath = HookPath + "github/"

// githubHook handles POST /api/hooks/github/{source}. It carries no bearer
// token: the credential is the X-Hub-Signature-256 over the body, under the
// git source's own webhook secret, which is why this endpoint sits outside
// the allowlist exactly as /api/agent/* and the application hook do.
//
// Every refusal is 404 -- an unknown source, a missing signature, a wrong one
// -- so the endpoint cannot be used to find out what a hub holds. A push that
// matches no application answers 202 with an empty list: a monorepo pushing a
// directory this hub does not deploy is the ordinary case, not an error.
func (a *api) githubHook(w http.ResponseWriter, r *http.Request) {
	// The raw bytes, before any decoding: the signature is over exactly what
	// was sent, and re-encoding a parsed body would sign something else.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	rows, err := a.svc.GitHubHookDeploy(r.Context(), r.PathValue("source"),
		r.Header.Get("X-GitHub-Event"), r.Header.Get(hub.HookSignatureHeader()), body)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusAccepted, rows)
}
