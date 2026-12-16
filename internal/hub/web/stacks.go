package web

import (
	"errors"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
)

// stacksPage is what "/admin/stacks" renders: every Redis database and Cloudflare tunnel still started with its
// secret on a command line, for the platform operator to start again one at a time.
type stacksPage struct {
	page
	Stacks []hub.StackRow
}

// handleStacks serves GET "/admin/stacks". Anyone but the platform operator is told the page does not exist.
func (s *server) handleStacks(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	rows, err := s.svc.StacksToReapply(r.Context(), viewer)
	if err != nil {
		s.stacksError(w, err)
		return
	}
	s.render(w, "stacks", stacksPage{page: s.newPage(r.Context(), "admin", viewer), Stacks: rows})
}

// handleReapplyDatabase serves POST "/admin/stacks/databases/{id}/reapply". The form is protected, like every
// dashboard form, by the session cookie's SameSite=Lax.
func (s *server) handleReapplyDatabase(w http.ResponseWriter, r *http.Request) {
	s.stacksError(w, s.svc.ReapplyDatabaseStack(r.Context(), viewerFrom(r.Context()), r.PathValue("id")), r)
}

// handleReapplyTunnel serves POST "/admin/stacks/tunnels/{host}/reapply".
func (s *server) handleReapplyTunnel(w http.ResponseWriter, r *http.Request) {
	s.stacksError(w, s.svc.ReapplyTunnel(r.Context(), viewerFrom(r.Context()), r.PathValue("host")), r)
}

// stacksError answers what a stacks page or re-apply ended in. With a request it redirects to the page when err is
// nil; a refusal is a 404 for anyone who may not see the page or the stack, and a 409 for one that cannot be started
// now.
func (s *server) stacksError(w http.ResponseWriter, err error, r ...*http.Request) {
	switch {
	case err == nil:
		if len(r) > 0 {
			http.Redirect(w, r[0], "/admin/stacks", http.StatusSeeOther)
		}
	case errors.Is(err, hub.ErrForbidden), errors.Is(err, store.ErrNotFound):
		notFound(w, "page")
	case errors.Is(err, hub.ErrHostUnreachable):
		http.Error(w, "the host is not reporting; try again when it is online", http.StatusConflict)
	case errors.Is(err, hub.ErrStackReapplying), errors.Is(err, hub.ErrDatabaseRemoving):
		http.Error(w, "this stack is already being re-applied", http.StatusConflict)
	default:
		s.serverError(w, err)
	}
}
