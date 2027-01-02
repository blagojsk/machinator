package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// tailPage is what the two tail pages render: which host and which unit or
// container is being followed, and the search the lines were narrowed by
// before they left the host. The stream itself is on page.StreamID.
type tailPage struct {
	page
	Host   model.Host
	Kind   string // "unit" or "container", for the heading and the back link
	Target string
	Match  string
}

// handleTailUnit serves GET "/hosts/{host}/units/{unit}/tail": it starts the
// follow and renders the page the lines arrive on.
func (s *server) handleTailUnit(w http.ResponseWriter, r *http.Request) {
	s.tail(w, r, "unit", r.PathValue("unit"))
}

// handleTailContainer serves
// GET "/hosts/{host}/containers/{container}/tail".
func (s *server) handleTailContainer(w http.ResponseWriter, r *http.Request) {
	s.tail(w, r, "container", r.PathValue("container"))
}

// tail starts one follow and renders its page. Reading logs changes nothing,
// so it is behind the viewer gate every other page is behind and not behind
// requireOperator: this is the same authority `GET .../logs` takes.
func (s *server) tail(w http.ResponseWriter, r *http.Request, kind, target string) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	principal := viewer.Principal()
	host, err := s.svc.ResolveHost(ctx, principal, r.PathValue("host"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "host")
			return
		}
		s.serverError(w, err)
		return
	}

	match := r.URL.Query().Get("match")
	lines, err := strconv.Atoi(r.URL.Query().Get("lines"))
	if err != nil {
		lines = 0 // the service's own default; a lines that is not a number is not worth a page of its own
	}
	q := hub.LogQuery{Lines: lines, Match: match, Since: r.URL.Query().Get("since")}

	var streamID string
	if kind == "unit" {
		streamID, err = s.svc.TailUnitLogs(ctx, principal, host, target, q)
	} else {
		streamID, err = s.svc.TailContainerLogs(ctx, principal, host, target, q)
	}
	if err != nil {
		// A host that is not reporting and a name the hub will not send are
		// the visitor's to read, not an internal failure: the page says so
		// where the log would have been.
		if errors.Is(err, hub.ErrForbidden) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, hub.ErrHostUnreachable) || errors.Is(err, model.ErrInvalidName) ||
			errors.Is(err, hub.ErrInvalidSince) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.serverError(w, err)
		return
	}

	p := s.newPage("fleet", viewer)
	p.StreamID = streamID
	s.render(w, "tail", tailPage{
		page:   p,
		Host:   host,
		Kind:   kind,
		Target: target,
		Match:  match,
	})
}
