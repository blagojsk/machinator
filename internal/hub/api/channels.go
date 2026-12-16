package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// channelRequest is the body POST /api/channels decodes into. Enabled is a
// pointer for the same reason checkRequest's is: true is the default, and a
// caller who explicitly asked for false must be told apart from one who left
// it out.
type channelRequest struct {
	Name    string            `json:"name" api:"required"`
	Kind    model.ChannelKind `json:"kind" api:"required"`
	Config  map[string]string `json:"config"`
	Enabled *bool             `json:"enabled"`
}

// createChannel handles POST /api/channels, replying with the created
// channel, redacted, and 201.
func (a *api) createChannel(w http.ResponseWriter, r *http.Request) {
	var req channelRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	c := model.Channel{Name: req.Name, Kind: req.Kind, Config: req.Config, Enabled: true}
	if req.Enabled != nil {
		c.Enabled = *req.Enabled
	}
	created, err := a.svc.AddChannel(r.Context(), principalFrom(r.Context()), c)
	if errors.Is(err, hub.ErrForbidden) {
		a.writeServiceError(w, err)
		return
	}
	if err != nil {
		// AddChannel's failures are all about the body the caller sent -- a
		// blank name, a name already taken, an unknown kind, a config
		// missing a field that kind requires -- and none of them is one of
		// Service's sentinels. That makes every one of them a 400, the same
		// posture createCheck takes for the same reason.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created.Redacted())
}

// listChannels handles GET /api/channels: every channel, redacted. Secrets
// in a channel's config -- a webhook URL, a bot token -- are stored as given
// and never appear in an API response.
func (a *api) listChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := a.svc.ListChannels(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, redactChannels(channels))
}

// redactChannels returns channels with every secret field in each one's
// Config replaced, the shape every API response carrying a Channel promises.
func redactChannels(channels []model.Channel) []model.Channel {
	out := make([]model.Channel, len(channels))
	for i, c := range channels {
		out[i] = c.Redacted()
	}
	return out
}

// deleteChannel handles DELETE /api/channels/{id}.
func (a *api) deleteChannel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	if err := a.svc.DeleteChannel(r.Context(), principalFrom(r.Context()), id); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testChannel handles POST /api/channels/{id}/test: it delivers a test
// notification straight to the channel and reports whether the delivery
// itself succeeded, the same ok-or-a-reason shape a restart answers with --
// a channel that is merely misconfigured is not the 503 or 504 a host that
// won't answer gets.
func (a *api) testChannel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	res, err := a.svc.TestChannel(r.Context(), principalFrom(r.Context()), id)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
