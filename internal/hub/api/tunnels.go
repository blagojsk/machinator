package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/model"
)

// The tunnel endpoints: the credentials under the organization, and the
// tunnel itself under the host it puts in front of the internet. Thin over
// Service exactly as every other handler here is.

// tunnelCredentialRequest is the body POST /api/tunnel-credentials decodes
// into. Neither the account id nor the token appears in a response:
// [model.TunnelCredential] has no field for either.
type tunnelCredentialRequest struct {
	Provider  string `json:"provider" api:"required"`
	Name      string `json:"name" api:"required"`
	AccountID string `json:"account_id" api:"required"`
	ZoneID    string `json:"zone_id" api:"required"`
	Token     string `json:"token" api:"required"`
}

// tunnelRequest is the body POST /api/hosts/{host}/tunnel decodes into:
// exactly one of the two, since a host is reached one way at a time.
type tunnelRequest struct {
	// Credential is a Cloudflare credential's id or name.
	Credential string `json:"credential"`
	// Relay is another host's id or name, which the hub generates a keypair
	// for rather than taking one.
	Relay string `json:"relay"`
}

// listTunnelCredentials handles GET /api/tunnel-credentials.
func (a *api) listTunnelCredentials(w http.ResponseWriter, r *http.Request) {
	creds, err := a.svc.ListTunnelCredentials(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, creds)
}

// createTunnelCredential handles POST /api/tunnel-credentials, replying with
// the created credential and 201 -- never with its token.
func (a *api) createTunnelCredential(w http.ResponseWriter, r *http.Request) {
	var req tunnelCredentialRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddTunnelCredential(r.Context(), principalFrom(r.Context()),
		model.TunnelProvider(req.Provider), req.Name, req.AccountID, req.ZoneID, req.Token)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteTunnelCredential handles DELETE /api/tunnel-credentials/{id}.
func (a *api) deleteTunnelCredential(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteTunnelCredential(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeRequestError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getTunnel handles GET /api/hosts/{host}/tunnel: whether the host is reached
// through one, which way, and the names it carries.
func (a *api) getTunnel(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	state, err := a.svc.TunnelState(r.Context(), principalFrom(r.Context()), host)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// setTunnel handles POST /api/hosts/{host}/tunnel, which is refused to everyone. It reads no body: a relay or a
// credential named there would be looked up before the refusal.
func (a *api) setTunnel(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	_, err := a.svc.AttachTunnel(r.Context(), principalFrom(r.Context()), host, model.TunnelCredential{})
	a.writeServiceError(w, err)
}

// deleteTunnel handles DELETE /api/hosts/{host}/tunnel.
func (a *api) deleteTunnel(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	if err := a.svc.DetachTunnel(r.Context(), principalFrom(r.Context()), host); err != nil {
		a.writeRequestError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
