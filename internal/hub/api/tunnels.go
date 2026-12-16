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

// setTunnel handles POST /api/hosts/{host}/tunnel. It answers with the state
// as it now reads, not with an outcome: the host is being sent its tunnel as
// this returns, and how that went arrives as a tunnel_configured or
// tunnel_failed event. What the provider was asked for, on the other hand,
// has already happened -- a wrong account id is a 400 here and not an event.
func (a *api) setTunnel(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req tunnelRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	if (req.Credential == "") == (req.Relay == "") {
		writeError(w, http.StatusBadRequest, "body: exactly one of credential and relay is required")
		return
	}
	principal := principalFrom(r.Context())
	var state model.TunnelState
	var err error
	if req.Relay != "" {
		var relay model.Host
		relay, err = a.svc.ResolveHost(r.Context(), principal, req.Relay)
		if err != nil {
			a.writeServiceError(w, err)
			return
		}
		state, err = a.svc.AttachRelay(r.Context(), principal, host, relay)
	} else {
		var cred model.TunnelCredential
		cred, err = a.svc.ResolveTunnelCredential(r.Context(), principal, req.Credential)
		if err != nil {
			a.writeServiceError(w, err)
			return
		}
		state, err = a.svc.AttachTunnel(r.Context(), principal, host, cred)
	}
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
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
