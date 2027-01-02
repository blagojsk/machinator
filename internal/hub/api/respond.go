package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Defaults and limits the API applies on top of whatever Service and store
// already enforce. They live here, next to the query parsing that reads them,
// rather than beside the flags a deployment sets — an agent's poll and a
// browser's since=1h are choices this package makes on its own.
const (
	maxRequestBody     = 4 << 20 // 4 MiB
	defaultMetricsSpan = time.Hour
	defaultEventsSpan  = 24 * time.Hour
	defaultChecksSpan  = 24 * time.Hour
	defaultStep        = 60 * time.Second
	defaultLines       = 100
	defaultLimit       = 100
	defaultWaitSeconds = 25
	maxWaitSeconds     = 30
)

// writeJSON encodes v as the response body with the given status. Every
// response the API sends goes through this or writeError, which is what keeps
// Content-Type: application/json a promise instead of a convention.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The header and status are already on the wire; an encoding failure here
	// is the client going away, not something a second write could fix.
	_ = json.NewEncoder(w).Encode(v)
}

// writeError answers with {"error": message} and status, the one error shape
// every endpoint uses.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// writePlanLimit is the hosted mode's own refusal: 402, and the plan and the
// limit beside the message, so a client that meets it can say what to do
// about it without a second request. It is a new response and never a changed
// one -- nothing that answered 200 before answers this.
func writePlanLimit(w http.ResponseWriter, err *model.PlanLimitError) {
	writeJSON(w, http.StatusPaymentRequired, map[string]any{
		"error":      "plan limit reached",
		"plan":       err.Plan,
		"host_limit": err.HostLimit,
	})
}

// writeList encodes list, guaranteeing an empty result is [] and never null:
// json.Marshal renders a nil slice as null, and every list this API returns
// promises otherwise.
func writeList[T any](w http.ResponseWriter, status int, list []T) {
	if list == nil {
		list = []T{}
	}
	writeJSON(w, status, list)
}

// tierHeader is the response header a metrics endpoint sets to the tier its
// series was read from -- raw samples, a 5-minute rollup or an hourly one --
// so a caller comparing two windows knows when it is comparing like with
// like. The body stays the bare array [Sample] etc. a metrics endpoint has
// always answered with: the tier is metadata about the response, not a new
// key folded into it.
const tierHeader = "X-Machinator-Tier"

// writeMetrics is writeList for a metrics endpoint: the same guarantee that
// an empty series is [] and never null, with the tier it came from set on
// tierHeader instead of wrapping the body.
func writeMetrics[T any](w http.ResponseWriter, tier model.Tier, list []T) {
	w.Header().Set(tierHeader, string(tier))
	writeList(w, http.StatusOK, list)
}

// decodeJSON reads a request body into v, capped at maxRequestBody. The limit
// is enforced with http.MaxBytesReader so an oversized body fails the read
// instead of being accepted and discarded.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	return json.NewDecoder(r.Body).Decode(v)
}

// writeServiceError maps an error from Service to the status the api spec
// assigns it. The switch is errors.Is throughout, per the sentinels Service
// documents — never a string compared against err.Error().
func (a *api) writeServiceError(w http.ResponseWriter, err error) {
	a.writeMappedError(w, err, false)
}

// writeRequestError is writeServiceError for the handlers whose request can be
// refused: a blank name, a severity that names nothing, a channel kind that
// does not exist. A refusal is answered 400 with its own text; an error that is
// neither a refusal nor a mapped sentinel is a logged 500, as everywhere.
func (a *api) writeRequestError(w http.ResponseWriter, err error) {
	a.writeMappedError(w, err, true)
}

// writeMappedError is the one place a Service error becomes a status. Whether
// the request can be refused is the only thing the two callers above differ
// in — so a sentinel added here reaches both of them and there is no second
// list to keep in step.
func (a *api) writeMappedError(w http.ResponseWriter, err error, request bool) {
	var planLimit *model.PlanLimitError
	switch {
	case errors.Is(err, context.Canceled):
		// The client is gone. There is nothing left to answer.
	case errors.As(err, &planLimit):
		writePlanLimit(w, planLimit)
	case errors.Is(err, hub.ErrOrganizationDisabled):
		writeError(w, http.StatusPaymentRequired, "subscription lapsed")
	case errors.Is(err, hub.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, hub.ErrTokenRestricted), errors.Is(err, hub.ErrNeedsEveryProject),
		errors.Is(err, hub.ErrNeedsContainerProject):
		// The one refusal whose reason is the whole point of it: a caller
		// told only "forbidden" would look for a scope that does not exist,
		// so this answers with the sentence Service wrote.
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, hub.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, model.ErrInvalidName):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, hub.ErrInvalidSince):
		writeError(w, http.StatusBadRequest, err.Error())
	case hub.IsAlertRefusal(err):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, hub.ErrWebhookRefused):
		writeError(w, http.StatusBadRequest, "webhook refused")
	case errors.Is(err, hub.ErrReleasesUnavailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, hub.ErrIncidentSubjectRequired):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, hub.ErrIncidentSubjectAmbiguous):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, hub.ErrHostUnreachable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, hub.ErrCommandTimeout):
		writeError(w, http.StatusGatewayTimeout, err.Error())
	case errors.Is(err, model.ErrInvalidSnooze):
		writeError(w, http.StatusBadRequest, err.Error())
	case request && hub.IsRefusal(err):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		a.log.Error("api: internal error", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

// resolveHost turns the {host} path value into a model.Host, writing the
// response itself and returning false when it could not.
func (a *api) resolveHost(w http.ResponseWriter, r *http.Request) (model.Host, bool) {
	host, err := a.svc.ResolveHost(r.Context(), principalFrom(r.Context()), r.PathValue("host"))
	if err != nil {
		a.writeServiceError(w, err)
		return model.Host{}, false
	}
	return host, true
}

// parseSince reads the since query parameter against now, or def when the
// caller left it out. hub.ParseSince treats "" as "no lower bound", which is
// not what an endpoint that promises a default window wants; this is the
// difference between the two.
func parseSince(r *http.Request, now time.Time, def time.Duration) (time.Time, error) {
	s := r.URL.Query().Get("since")
	if s == "" {
		return now.Add(-def), nil
	}
	t, err := hub.ParseSince(s, now)
	if err != nil {
		return time.Time{}, fmt.Errorf("since: %w", err)
	}
	return t, nil
}

// parseStep reads the step query parameter in seconds, defaulting to
// defaultStep and flooring at one second.
func parseStep(r *http.Request) (time.Duration, error) {
	s := r.URL.Query().Get("step")
	if s == "" {
		return defaultStep, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("step: %v", err)
	}
	if n < 1 {
		n = 1
	}
	return time.Duration(n) * time.Second, nil
}

// parseIntParam reads one integer query parameter, defaulting to def when the
// caller left it out. It is shared by every endpoint that takes a plain count
// — limit, lines, wait — so a malformed one always fails the same way.
func parseIntParam(r *http.Request, name string, def int) (int, error) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%s: %v", name, err)
	}
	return n, nil
}

// parseWait reads the wait query parameter in seconds for the agent's long
// poll, defaulting to 25 and capping at 30 — the same cap WaitCommands applies
// on its own, made explicit here because it is part of what the api spec
// promises a caller of this endpoint.
func parseWait(r *http.Request) (time.Duration, error) {
	n, err := parseIntParam(r, "wait", defaultWaitSeconds)
	if err != nil {
		return 0, err
	}
	if n > maxWaitSeconds {
		n = maxWaitSeconds
	}
	if n < 0 {
		n = 0
	}
	return time.Duration(n) * time.Second, nil
}
