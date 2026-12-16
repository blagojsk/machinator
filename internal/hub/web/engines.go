package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// engineSeriesJSON is one line of an engine chart; a nil value is a point the engine did not answer.
type engineSeriesJSON struct {
	Label  string     `json:"label"`
	Values []*float64 `json:"values"`
}

// engineMetricsJSON is the body of "/ui/hosts/{host}/engines/{engine}/metrics.json". Present says per point
// whether the engine answered, so the page can label a stretch where it did not instead of drawing a zero.
type engineMetricsJSON struct {
	Kind    string             `json:"kind"`
	T       []int64            `json:"t"`
	Present []bool             `json:"present"`
	Series  []engineSeriesJSON `json:"series"`
}

// number returns a pointer to v, for a series point.
func number(v int64) *float64 {
	f := float64(v)
	return &f
}

// newEngineMetricsJSON lays a target's samples out as the lines its chart draws: connections used and allowed for
// PostgreSQL, the four connection counts for nginx.
func newEngineMetricsJSON(kind model.EngineKind, samples []model.EngineSample) engineMetricsJSON {
	out := engineMetricsJSON{Kind: string(kind), T: make([]int64, len(samples)), Present: make([]bool, len(samples))}
	var labels []string
	switch kind {
	case model.EngineKindPostgreSQL:
		labels = []string{"connections used", "connections allowed"}
	default:
		labels = []string{"active", "reading", "writing", "waiting"}
	}
	out.Series = make([]engineSeriesJSON, len(labels))
	for i, label := range labels {
		out.Series[i] = engineSeriesJSON{Label: label, Values: make([]*float64, len(samples))}
	}
	for i, s := range samples {
		out.T[i], out.Present[i] = s.At.Unix(), s.Present
		if !s.Present {
			continue
		}
		switch {
		case s.PostgreSQL != nil:
			out.Series[0].Values[i], out.Series[1].Values[i] = number(s.PostgreSQL.ConnectionsUsed), number(s.PostgreSQL.ConnectionsMax)
		case s.Nginx != nil:
			out.Series[0].Values[i], out.Series[1].Values[i] = number(s.Nginx.ActiveConnections), number(s.Nginx.Reading)
			out.Series[2].Values[i], out.Series[3].Values[i] = number(s.Nginx.Writing), number(s.Nginx.Waiting)
		}
	}
	return out
}

// handleEngineMetricsJSON serves the chart data one engine target's card fetches after the page loads.
func (s *server) handleEngineMetricsJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	host, err := s.svc.ResolveHost(ctx, principal, r.PathValue("host"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "host")
			return
		}
		s.serverError(w, err)
		return
	}
	q := r.URL.Query()
	sinceParam := q.Get("since")
	if sinceParam == "" {
		sinceParam = "1h"
	}
	since, err := hub.ParseSince(sinceParam, s.svc.Now())
	if err != nil {
		http.Error(w, "bad since", http.StatusBadRequest)
		return
	}
	step := defaultMetricsStep
	if raw := q.Get("step"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			http.Error(w, "bad step", http.StatusBadRequest)
			return
		}
		step = n
	}
	target, err := s.svc.Engines(ctx, principal, host.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	var kind model.EngineKind
	for _, t := range target {
		if t.Name == r.PathValue("engine") {
			kind = t.Kind
		}
	}
	if kind == "" {
		notFound(w, "engine")
		return
	}
	samples, _, err := s.svc.EngineMetrics(ctx, principal, host, r.PathValue("engine"), since, time.Duration(step)*time.Second)
	if err != nil {
		s.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(newEngineMetricsJSON(kind, samples)); err != nil {
		s.log.Error("web: encode engine metrics", "host", host.Name, "error", err)
	}
}

// handleSetEngine serves "POST /hosts/{host}/engines": the form on a host's page. requireOperator has already
// turned back a viewer. The URL field is read and handed to Service and is in no response, redirect or log line.
func (s *server) handleSetEngine(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	param := r.PathValue("host")
	host, err := s.svc.ResolveHost(ctx, principal, param)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "host")
			return
		}
		s.serverError(w, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	_, _, err = s.svc.SetEngine(ctx, principal, host, hub.EngineInput{
		Kind:     model.EngineKind(r.PostFormValue("kind")),
		Name:     r.PostFormValue("name"),
		Database: r.PostFormValue("database"),
		URL:      r.PostFormValue("url"),
	})
	switch {
	case err == nil:
	case errors.Is(err, model.ErrInvalidEngine), errors.Is(err, model.ErrInvalidName), errors.Is(err, store.ErrNoSecretsKey):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "host")
		return
	default:
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/hosts/"+url.PathEscape(param)+"#engines", http.StatusSeeOther)
}

// handleRemoveEngine serves "POST /hosts/{host}/engines/{engine}/remove": the button on one engine target's card.
func (s *server) handleRemoveEngine(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	param := r.PathValue("host")
	host, err := s.svc.ResolveHost(ctx, principal, param)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "host")
			return
		}
		s.serverError(w, err)
		return
	}
	if err := s.svc.RemoveEngine(ctx, principal, host, r.PathValue("engine")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "engine")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/hosts/"+url.PathEscape(param)+"#engines", http.StatusSeeOther)
}

// engineRow is one engine target on a host's page, with what its card says already worked out.
type engineRow struct {
	Name    string
	Kind    model.EngineKind
	Managed bool // reached through a managed database rather than a URL
	Latest  *model.EngineSample
	// Summary is the newest sample as one line, empty before the first.
	Summary string
	// Answering is whether the newest sample says the engine answered.
	Answering bool
}

// newEngineRows turns a host's targets into what the template prints. A URL is not a field of the target, so there
// is none to leave out here.
func newEngineRows(targets []model.EngineTarget) []engineRow {
	rows := make([]engineRow, 0, len(targets))
	for _, t := range targets {
		row := engineRow{Name: t.Name, Kind: t.Kind, Managed: t.DatabaseID != "", Latest: t.Latest}
		if t.Latest != nil {
			row.Answering = t.Latest.Present
			row.Summary = engineSummary(*t.Latest)
		}
		rows = append(rows, row)
	}
	return rows
}

// engineSummary is the newest sample as a line a person reads.
func engineSummary(s model.EngineSample) string {
	switch {
	case s.PostgreSQL != nil:
		p := s.PostgreSQL
		line := strconv.FormatInt(p.ConnectionsUsed, 10) + " of " + strconv.FormatInt(p.ConnectionsMax, 10) +
			" connections, " + formatBytes(uint64(max(p.DatabaseBytes, 0)))
		if p.CacheHitRatio != nil {
			line += ", cache hit " + strconv.FormatFloat(*p.CacheHitRatio*100, 'f', 1, 64) + "%"
		}
		if p.IsReplica {
			line += ", replica " + strconv.FormatFloat(p.ReplicationLagSeconds, 'f', 1, 64) + "s behind"
		}
		return line
	case s.Nginx != nil:
		n := s.Nginx
		return strconv.FormatInt(n.ActiveConnections, 10) + " active, " + strconv.FormatInt(n.Reading, 10) +
			" reading, " + strconv.FormatInt(n.Writing, 10) + " writing, " + strconv.FormatInt(n.Waiting, 10) +
			" waiting, " + strconv.FormatInt(n.Requests, 10) + " requests served"
	}
	return ""
}
