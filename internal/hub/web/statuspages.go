package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// statusPagesListPage is what "/status-pages" renders: every page the
// organization holds, and -- for a role that may write -- the form that
// creates one.
type statusPagesListPage struct {
	page
	CanEdit bool
	Pages   []model.StatusPage

	// What a rejected "New page" submission echoes back, so a mistake does
	// not cost the visitor everything they had typed.
	Slug        string
	Title       string
	Description string
	Error       string
}

// handleStatusPagesList serves "GET /status-pages": the organization's
// status pages, each linking its editor and its public page, and the "New
// page" form for a role that may create one. A viewer sees the same list
// with no form -- CanEdit is what the template renders on.
func (s *server) handleStatusPagesList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	pages, err := s.svc.ListStatusPages(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, "statuspages", statusPagesListPage{
		page:    s.newPage(ctx, "status-pages", viewer),
		CanEdit: canOperate(viewer.Role),
		Pages:   pages,
	})
}

// handleCreateStatusPage serves "POST /status-pages": create a page with no
// checks yet and go straight to its editor, where checks are added.
// requireOperator has already turned back a viewer before this runs.
func (s *server) handleCreateStatusPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	req := model.StatusPage{
		Slug:        r.PostFormValue("slug"),
		Title:       r.PostFormValue("title"),
		Description: r.PostFormValue("description"),
		Enabled:     true,
		Checks:      []int64{},
	}
	created, err := s.svc.AddStatusPage(ctx, viewer.Principal(), req)
	if err != nil {
		if !hub.IsRefusal(err) {
			s.serverError(w, err)
			return
		}
		pages, listErr := s.svc.ListStatusPages(ctx, viewer.Principal())
		if listErr != nil {
			s.serverError(w, listErr)
			return
		}
		s.renderStatus(w, http.StatusBadRequest, "statuspages", statusPagesListPage{
			page:        s.newPage(ctx, "status-pages", viewer),
			CanEdit:     true,
			Pages:       pages,
			Slug:        req.Slug,
			Title:       req.Title,
			Description: req.Description,
			Error:       err.Error(),
		})
		return
	}
	http.Redirect(w, r, "/status-pages/"+strconv.FormatInt(created.ID, 10), http.StatusSeeOther)
}

// statusPageEditorPage is what "/status-pages/{id}" renders: the page's own
// fields, its checks in display order, and the organization's other checks
// -- addable for a role that may write, shown as plain rows for a viewer.
type statusPageEditorPage struct {
	page
	CanEdit     bool
	ID          int64
	Slug        string
	Title       string
	Description string
	Selected    []model.Check // the page's own checks, in the order it shows them
	Addable     []model.Check // the organization's other checks, name order
	Error       string
}

// handleStatusPageEditor serves "GET /status-pages/{id}". A page held by
// another organization is [store.ErrNotFound] from Service.StatusPage, which
// reads exactly like an id that names nothing at all: 404 either way.
func (s *server) handleStatusPageEditor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "status page")
		return
	}
	pg, err := s.svc.StatusPage(ctx, viewer.Principal(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "status page")
			return
		}
		s.serverError(w, err)
		return
	}
	s.renderStatusPageEditor(w, r, viewer, http.StatusOK, pg.ID, pg.Slug, pg.Title, pg.Description, pg.Checks, "")
}

// handleUpdateStatusPage serves "POST /status-pages/{id}": every submit
// button in the editor's one form posts here, whether it is the "Save"
// button, a "move" or "remove" on one row, or "Add" from the addable
// select. The move/remove/add cases first rewrite the posted check order
// exactly the way the drag-and-drop script already rewrites the hidden
// inputs it draws that order from; every case then saves the whole page
// through the one call [hub.Service.UpdateStatusPage] wholesale replaces
// it with, since that is the only write status pages have -- there is no
// partial update to fall back to. requireOperator has already turned back
// a viewer before this runs.
func (s *server) handleUpdateStatusPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "status page")
		return
	}
	current, err := s.svc.StatusPage(ctx, viewer.Principal(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "status page")
			return
		}
		s.serverError(w, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	checks := parseCheckIDs(r.PostForm["checks"])
	switch {
	case r.PostForm.Has("move_up"):
		checks = moveCheck(checks, formCheckID(r, "move_up"), -1)
	case r.PostForm.Has("move_down"):
		checks = moveCheck(checks, formCheckID(r, "move_down"), 1)
	case r.PostForm.Has("remove"):
		checks = removeCheck(checks, formCheckID(r, "remove"))
	case r.PostForm.Has("add_submit"):
		checks = addCheck(checks, formCheckID(r, "add"))
	}

	update := model.StatusPage{
		Slug:        r.PostFormValue("slug"),
		Title:       r.PostFormValue("title"),
		Description: r.PostFormValue("description"),
		Enabled:     current.Enabled,
		Checks:      checks,
	}
	saved, err := s.svc.UpdateStatusPage(ctx, viewer.Principal(), id, update)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "status page")
			return
		}
		if !hub.IsRefusal(err) {
			s.serverError(w, err)
			return
		}
		s.renderStatusPageEditor(w, r, viewer, http.StatusBadRequest, id, update.Slug, update.Title, update.Description, update.Checks, err.Error())
		return
	}
	http.Redirect(w, r, "/status-pages/"+strconv.FormatInt(saved.ID, 10), http.StatusSeeOther)
}

// handleDeleteStatusPageForm serves "POST /status-pages/{id}/delete", the
// editor's confirm-then-delete button. requireOperator has already turned
// back a viewer before this runs.
func (s *server) handleDeleteStatusPageForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "status page")
		return
	}
	if err := s.svc.DeleteStatusPage(ctx, viewer.Principal(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "status page")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/status-pages", http.StatusSeeOther)
}

// renderStatusPageEditor loads the organization's checks and renders the
// editor around whatever fields and check order the caller has -- the page
// as stored, on a plain GET, or what a rejected save just tried, so a
// mistake does not cost the visitor their edit.
func (s *server) renderStatusPageEditor(
	w http.ResponseWriter, r *http.Request, viewer hub.Viewer, status int,
	id int64, slug, title, description string, checkIDs []int64, errMsg string,
) {
	all, err := s.svc.Checks(r.Context(), viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	selected, addable := splitChecks(checkModels(all), checkIDs)
	s.renderStatus(w, status, "statuspage-editor", statusPageEditorPage{
		page:        s.newPage(r.Context(), "status-pages", viewer),
		CanEdit:     canOperate(viewer.Role),
		ID:          id,
		Slug:        slug,
		Title:       title,
		Description: description,
		Selected:    selected,
		Addable:     addable,
		Error:       errMsg,
	})
}

// parseCheckIDs turns the editor form's "checks" values -- one hidden input
// per row, in display order -- back into ids. A value that does not parse
// is dropped rather than failing the request: the editor's own template
// never emits one, so this only guards a tampered form.
func parseCheckIDs(raw []string) []int64 {
	ids := make([]int64, 0, len(raw))
	for _, v := range raw {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// formCheckID reads one submit button's value as a check id -- 0 when it is
// missing or does not parse, which every helper below reads as "no such
// check" and leaves the list exactly as it was.
func formCheckID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PostFormValue(name), 10, 64)
	return id
}

// moveCheck swaps id with its neighbour dir positions away: -1 is "move up",
// 1 is "move down". Moving the first row up, or the last row down, has
// nothing to do and leaves the list unchanged.
func moveCheck(ids []int64, id int64, dir int) []int64 {
	for i, v := range ids {
		if v != id {
			continue
		}
		j := i + dir
		if j < 0 || j >= len(ids) {
			return ids
		}
		ids[i], ids[j] = ids[j], ids[i]
		return ids
	}
	return ids
}

// removeCheck drops id from the list. Removing one that is not there is a
// no-op, which is what a resubmit of a stale form deserves.
func removeCheck(ids []int64, id int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, v := range ids {
		if v != id {
			out = append(out, v)
		}
	}
	return out
}

// addCheck appends id to the list, unless it is 0 -- nothing chosen in the
// "add a check" select -- or already there.
func addCheck(ids []int64, id int64) []int64 {
	if id == 0 {
		return ids
	}
	for _, v := range ids {
		if v == id {
			return ids
		}
	}
	return append(ids, id)
}

// checkModels strips the latest-result half off Service.Checks's rows: the
// editor's two lists only ever show a check's name.
func checkModels(statuses []hub.CheckStatus) []model.Check {
	out := make([]model.Check, len(statuses))
	for i, c := range statuses {
		out[i] = c.Check
	}
	return out
}

// splitChecks turns the organization's checks and a page's ordered ids into
// the editor's two lists: the page's own checks in that order, and every
// other check, in the name order Service.Checks already returned them in.
// An id that names no check ListChecks knows about is silently dropped --
// status_page_checks cascades when a check is deleted, so this only guards
// against a stale or tampered form.
func splitChecks(all []model.Check, order []int64) (selected, addable []model.Check) {
	byID := make(map[int64]model.Check, len(all))
	for _, c := range all {
		byID[c.ID] = c
	}
	seen := make(map[int64]bool, len(order))
	for _, id := range order {
		if c, ok := byID[id]; ok {
			selected = append(selected, c)
			seen[id] = true
		}
	}
	for _, c := range all {
		if !seen[c.ID] {
			addable = append(addable, c)
		}
	}
	return selected, addable
}
