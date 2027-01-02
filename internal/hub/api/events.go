package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// listEvents handles GET /api/events?host=&kind=&since=24h&limit=100, newest
// first.
func (a *api) listEvents(w http.ResponseWriter, r *http.Request) {
	filter, ok := a.eventFilter(w, r)
	if !ok {
		return
	}
	events, err := a.svc.Events(r.Context(), principalFrom(r.Context()), filter)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, events)
}

// eventFilter builds a store.EventFilter from the query string, resolving
// host through the same id-or-name lookup every other endpoint uses. It
// writes the response and returns false on the first bad parameter.
func (a *api) eventFilter(w http.ResponseWriter, r *http.Request) (store.EventFilter, bool) {
	q := r.URL.Query()
	f := store.EventFilter{Kind: q.Get("kind")}

	if name := q.Get("host"); name != "" {
		host, err := a.svc.ResolveHost(r.Context(), principalFrom(r.Context()), name)
		if err != nil {
			a.writeServiceError(w, err)
			return store.EventFilter{}, false
		}
		f.HostID = host.ID
	}

	since, err := parseSince(r, time.Now(), defaultEventsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return store.EventFilter{}, false
	}
	f.Since = since

	limit, err := parseIntParam(r, "limit", defaultLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return store.EventFilter{}, false
	}
	f.Limit = limit

	return f, true
}

// exportEvents handles GET /api/events/export?since=&format=jsonl|csv: the
// audit trail export, streamed as each row is read from the store rather
// than buffered whole in memory first -- an export exists precisely because
// the ordinary event log has already been pruned or is too wide to page
// through.
//
// since follows the same grammar as every other endpoint's, but empty means
// no lower bound here rather than the 24 hours a page falls back to: an
// export that did not ask for a window is asking for everything.
func (a *api) exportEvents(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "csv" {
		writeError(w, http.StatusBadRequest, "format must be jsonl or csv")
		return
	}
	since, err := hub.ParseSince(r.URL.Query().Get("since"), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "since: "+err.Error())
		return
	}

	flusher, _ := w.(http.Flusher)
	principal := principalFrom(r.Context())

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv")
		cw := csv.NewWriter(w)
		// csv.Writer buffers, and this is deferred rather than left to the
		// per-row Flush below so the header row still reaches the response
		// when there are no events to export: nothing else would ever flush
		// it.
		defer cw.Flush()
		if err := cw.Write(hub.EventCSVHeader); err != nil {
			a.log.Error("api: export events", "error", err)
			return
		}
		err = a.svc.ExportEvents(r.Context(), principal, since, store.EventCursor{}, func(e model.Event) error {
			if err := cw.Write(hub.EventCSVRow(e)); err != nil {
				return err
			}
			cw.Flush()
			if flusher != nil {
				flusher.Flush()
			}
			return cw.Error()
		})
	} else {
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		err = a.svc.ExportEvents(r.Context(), principal, since, store.EventCursor{}, func(e model.Event) error {
			if err := enc.Encode(e); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		})
	}
	if err != nil {
		// The response has already started -- headers are sent, and possibly
		// rows -- so there is nothing left to answer with but the log.
		a.log.Error("api: export events", "error", err)
	}
}
