package web

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// The dashboard's previews: under each base application the previews made of it, a remove button on each, a form
// that creates one, and for an owner or an admin the settings form. Every write goes through Service, whose own
// checks say who may: the page draws a control only where its post would be let in, and the post is refused all the
// same where it would not.

// previewRow is one preview as a table shows it.
type previewRow struct {
	ID        string
	Name      string
	For       string
	Status    model.PreviewStatus
	Commit    string
	URL       string
	LastError string
	Since     time.Time
	// CanRemove is true while the preview is active: a removing one has nothing left to ask for.
	CanRemove bool
}

// previewPanel is everything the previews block of one base application shows.
type previewPanel struct {
	// Show is false for an application that has no previews and nobody here could turn any on or make one.
	Show         bool
	Rows         []previewRow
	Enabled      bool
	CanCreate    bool
	CanConfigure bool
	Settings     model.PreviewSettings
	Hosts        []hostOption
}

// previewFor says what a preview was made for: a pull request's number, or a branch.
func previewFor(pv model.Preview) string {
	if pv.Kind == model.PreviewPullRequest {
		return "pull request #" + strconv.Itoa(pv.Number)
	}
	return "branch " + pv.Ref
}

// previewsByBase buckets previews by the application they are copies of, oldest first as Service returned them.
func previewsByBase(rows []model.Preview) map[string][]model.Preview {
	out := make(map[string][]model.Preview)
	for _, pv := range rows {
		out[pv.BaseApplicationID] = append(out[pv.BaseApplicationID], pv)
	}
	return out
}

// previewPanelFor builds one application's block from the reads the page made once for all of them.
func previewPanelFor(viewer hub.Viewer, app model.Application, rows []model.Preview,
	settings map[string]model.PreviewSettings, hosts []hostOption) previewPanel {
	s, configured := settings[app.ID]
	if !configured {
		s = model.DefaultPreviewSettings()
		s.ApplicationID = app.ID
	}
	panel := previewPanel{
		Enabled:      s.Enabled,
		CanCreate:    s.Enabled && viewer.CanOperateIn(app.ProjectID),
		CanConfigure: viewer.CanConfigurePreviews(),
		Settings:     s,
		Hosts:        hosts,
	}
	for _, pv := range rows {
		panel.Rows = append(panel.Rows, previewRow{
			ID: pv.ID, Name: pv.Name, For: previewFor(pv), Status: pv.Status, Commit: shortSHA(pv.Commit), URL: pv.URL,
			LastError: pv.LastError, Since: pv.CreatedAt,
			CanRemove: pv.Status == model.PreviewActive && viewer.CanOperateIn(app.ProjectID),
		})
	}
	panel.Show = len(panel.Rows) > 0 || panel.CanCreate || panel.CanConfigure
	return panel
}

func shortSHA(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

// previewHostOptions lists the hosts a settings form may name, by name.
func previewHostOptions(hostNames map[string]string) []hostOption {
	out := make([]hostOption, 0, len(hostNames))
	for id, name := range hostNames {
		out = append(out, hostOption{ID: id, Name: name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// previewRefusal answers the refusals Service names for previews with the status they mean and its sentence, and
// returns true; any other error is the caller's to answer.
func (s *server) previewRefusal(w http.ResponseWriter, err error) bool {
	switch {
	case hub.IsPreviewConflict(err):
		http.Error(w, err.Error(), http.StatusConflict)
	case hub.IsPreviewInvalid(err):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, hub.ErrPreviewDeploy):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		return false
	}
	return true
}

// formInt reads an optional whole number field: nil when it is blank, and an error the visitor may read when it is
// not a number.
func formInt(r *http.Request, name string) (*int, error) {
	raw := strings.TrimSpace(r.FormValue(name))
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return nil, &formError{name + " must be a whole number"}
	}
	return &n, nil
}

// formError is a sentence about a form field, safe to show.
type formError struct{ msg string }

func (e *formError) Error() string { return e.msg }

// handlePreviewSettings serves POST "/applications/{id}/previews/settings".
func (s *server) handlePreviewSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	enabled := r.FormValue("enabled") != ""
	host := strings.TrimSpace(r.FormValue("host"))
	in := hub.PreviewSettingsUpdate{Enabled: &enabled, Host: &host}
	var err error
	if in.MaxCount, err = formInt(r, "max_count"); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if in.MaxAgeDays, err = formInt(r, "max_age_days"); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if raw := strings.TrimSpace(r.FormValue("cpus")); raw != "" {
		cpus, perr := strconv.ParseFloat(raw, 64)
		if perr != nil {
			http.Error(w, "cpus must be a number, e.g. 0.5", http.StatusBadRequest)
			return
		}
		in.CPUs = &cpus
	}
	if raw := strings.TrimSpace(r.FormValue("memory")); raw != "" {
		memory, perr := strconv.ParseUint(raw, 10, 64)
		if perr != nil {
			http.Error(w, "memory must be a whole number of bytes", http.StatusBadRequest)
			return
		}
		in.Memory = &memory
	}
	if _, err := s.svc.SetPreviewSettings(ctx, principal, r.PathValue("id"), in); err != nil {
		if !s.previewRefusal(w, err) {
			s.serverError(w, err)
		}
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// handleCreatePreview serves POST "/applications/{id}/previews".
func (s *server) handleCreatePreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	number, err := formInt(r, "pull_request")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := hub.PreviewRequest{
		ApplicationID: r.PathValue("id"),
		Branch:        strings.TrimSpace(r.FormValue("branch")),
		Label:         strings.TrimSpace(r.FormValue("label")),
	}
	if number != nil {
		req.PullRequest = *number
	}
	if _, err := s.svc.CreatePreview(ctx, principal, req); err != nil {
		if !s.previewRefusal(w, err) {
			s.serverError(w, err)
		}
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// handleRemovePreview serves POST "/previews/{id}/remove".
func (s *server) handleRemovePreview(w http.ResponseWriter, r *http.Request) {
	if _, err := s.svc.RemovePreview(r.Context(), viewerFrom(r.Context()).Principal(), r.PathValue("id")); err != nil {
		if !s.previewRefusal(w, err) {
			s.serverError(w, err)
		}
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// previewData reads what every application's previews block needs, in two reads whatever the number of applications.
func (s *server) previewData(ctx context.Context, principal model.Principal) (map[string][]model.Preview,
	map[string]model.PreviewSettings, error) {
	rows, err := s.svc.Previews(ctx, principal, hub.PreviewFilter{})
	if err != nil {
		return nil, nil, err
	}
	settings, err := s.svc.AllPreviewSettings(ctx, principal)
	if err != nil {
		return nil, nil, err
	}
	return previewsByBase(rows), settings, nil
}
