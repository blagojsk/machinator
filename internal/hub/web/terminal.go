package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// terminalPage is what the terminal page renders: which host and container the
// shell is on, and the session itself. The output arrives on page.StreamID,
// through the one /ui/stream connection the layout opens.
type terminalPage struct {
	page
	Host      model.Host
	Terminal  hub.Terminal
	HostParam string // the path segment this page was reached by, escaped for reuse in a URL
}

// handleOpenHostTerminal serves POST "/hosts/{host}/terminal": it opens a shell
// on the host and renders the page it is typed into.
//
// A POST rather than a link, and behind requireOperator, because opening one is
// an act on the host — the strongest the dashboard offers. It renders rather
// than redirecting: the session is named in the page, and a redirect would
// leave a URL that opened a second terminal every time somebody reloaded it.
func (s *server) handleOpenHostTerminal(w http.ResponseWriter, r *http.Request) {
	s.openTerminal(w, r, "")
}

// handleOpenContainerTerminal serves
// POST "/hosts/{host}/containers/{container}/terminal".
func (s *server) handleOpenContainerTerminal(w http.ResponseWriter, r *http.Request) {
	s.openTerminal(w, r, r.PathValue("container"))
}

// openTerminal opens one session and renders its page.
func (s *server) openTerminal(w http.ResponseWriter, r *http.Request, container string) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	principal := viewer.Principal()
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

	terminal, err := s.svc.OpenTerminal(ctx, principal, host, container)
	if err != nil {
		s.terminalError(w, err)
		return
	}

	p := s.newPage(ctx, "fleet", viewer)
	p.StreamID = terminal.StreamID
	s.render(w, "terminal", terminalPage{
		page:      p,
		Host:      host,
		Terminal:  terminal,
		HostParam: url.PathEscape(param),
	})
}

// handleTerminalInput serves POST "/ui/terminals/{id}/input": one line typed
// into the session, or the interrupt the Ctrl-C button sends.
func (s *server) handleTerminalInput(w http.ResponseWriter, r *http.Request) {
	data := r.FormValue("line") + "\n"
	if r.FormValue("key") == terminalKeyInterrupt {
		// A line and an interrupt are the two things the page can send, and
		// only the first is text: ^C is what stops whatever is running, and
		// without it the only way out of a wedged command is closing the
		// session.
		data = "\x03"
	}
	if err := s.svc.SendTerminalInput(r.Context(), viewerFrom(r.Context()).Principal(),
		r.PathValue("id"), data); err != nil {
		s.terminalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// terminalKeyInterrupt is the key field's one value: the page sends a line
// unless it says this.
const terminalKeyInterrupt = "interrupt"

// handleCloseTerminal serves POST "/ui/terminals/{id}/close": the Close button.
// Closing the page ends a session on its own — the connection watching the
// output is what holds it open — and this is for saying so deliberately.
func (s *server) handleCloseTerminal(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CloseTerminal(r.Context(), viewerFrom(r.Context()).Principal(), r.PathValue("id")); err != nil {
		s.terminalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// terminalError answers what a terminal refused. Every case but the last is
// the visitor's to read where the shell would have been: a host that cannot
// carry one, a session that has ended, a role that may only look.
func (s *server) terminalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "terminal")
	case errors.Is(err, hub.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, model.ErrInvalidName):
		// The request's own fault, and the same status the API gives it.
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, hub.ErrHostUnreachable), errors.Is(err, hub.ErrTerminalUnavailable),
		errors.Is(err, hub.ErrTerminalNotReading):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		s.serverError(w, err)
	}
}
