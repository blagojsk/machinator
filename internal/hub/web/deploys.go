package web

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The dashboard's deploys: a button on each application, and one page per
// deployment showing the build log. Both go through exactly the Service
// calls the API's own handlers use, so an application another organization
// holds is 404 here as it is everywhere else, and the action event a deploy
// writes is the one Service already writes rather than a second one.

// deploymentRow is one deployment as a table shows it, everything already
// resolved, so the template only places what this struct decided.
type deploymentRow struct {
	ID     string
	Number int
	Host   string
	Kind   model.DeploymentKind
	Status model.DeploymentStatus
	Commit string
	When   time.Time
}

// deploymentPage is what "/deployments/{id}" renders.
type deploymentPage struct {
	page
	Deployment  model.Deployment
	Application string
	Host        string
	Images      []imageRow
}

// imageRow is one service of a deployment's image set, sorted by service so
// two deployments of the same application read down the page in the same
// order.
type imageRow struct {
	Service string
	Image   string
}

// handleDeployment serves "/deployments/{id}": one deployment with the whole
// build log its host sent back.
func (s *server) handleDeployment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	principal := viewer.Principal()

	d, err := s.svc.Deployment(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "deployment")
			return
		}
		s.serverError(w, err)
		return
	}
	// Both names are looked up rather than read off the row: something
	// renamed since the deploy should read by the name it has now. Neither
	// is fatal — a host removed since then leaves its id on the page, which
	// is still what the deployment was about.
	application := d.ApplicationID
	if app, err := s.svc.Application(ctx, principal, d.ApplicationID); err == nil {
		application = app.Name
	}
	host := d.HostID
	if h, err := s.svc.ResolveHost(ctx, principal, d.HostID); err == nil {
		host = h.Name
	}
	s.render(w, "deployment", deploymentPage{
		// The stream is set only while the deploy is running on this hub
		// process, and it is what makes the layout's one live connection
		// carry this build log as well as everything else.
		page:        s.deploymentPage(ctx, viewer, d.StreamID),
		Deployment:  d,
		Application: application,
		Host:        host,
		Images:      imageRows(d.ImageSet),
	})
}

// deploymentPage is the page value a deployment renders around: the ordinary
// one, plus the stream its build log is arriving on while it runs.
func (s *server) deploymentPage(ctx context.Context, viewer hub.Viewer, streamID string) page {
	p := s.newPage(ctx, "projects", viewer)
	p.StreamID = streamID
	return p
}

// handleDeployApplication serves POST "/applications/{id}/deploy".
func (s *server) handleDeployApplication(w http.ResponseWriter, r *http.Request) {
	s.queueFromForm(w, r, false)
}

// handleRollbackApplication serves POST "/applications/{id}/rollback", with
// an optional "to" field naming which deployment to put back.
func (s *server) handleRollbackApplication(w http.ResponseWriter, r *http.Request) {
	s.queueFromForm(w, r, true)
}

// queueFromForm is both buttons. Neither waits for anything: a deploy is
// minutes of work on a host, so the page it redirects to is where its
// progress shows up.
func (s *server) queueFromForm(w http.ResponseWriter, r *http.Request, rollback bool) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	app, err := s.svc.Application(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "application")
			return
		}
		s.serverError(w, err)
		return
	}
	if rollback {
		_, err = s.svc.Rollback(ctx, principal, app, r.FormValue("to"), "")
	} else {
		_, err = s.svc.Deploy(ctx, principal, app, "", "")
	}
	switch {
	case err == nil:
	case errors.Is(err, hub.ErrNoHosts), errors.Is(err, hub.ErrNothingToRollBackTo):
		// Not a failure of the hub: the application is not in a state this
		// button can act on, and Service's own sentence is the whole of what
		// the operator needs.
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	default:
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// imageRows turns a deployment's image set into the sorted rows a page
// shows.
func imageRows(set map[string]string) []imageRow {
	rows := make([]imageRow, 0, len(set))
	for service, image := range set {
		rows = append(rows, imageRow{Service: service, Image: image})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Service < rows[j].Service })
	return rows
}

// deploymentRows is the recent history one application's card shows, host
// ids already resolved to the names the page read once for the whole fleet.
func deploymentRows(deployments []model.Deployment, hostNames map[string]string) []deploymentRow {
	rows := make([]deploymentRow, 0, len(deployments))
	for _, d := range deployments {
		host := hostNames[d.HostID]
		if host == "" {
			host = d.HostID
		}
		when := d.FinishedAt
		if when.IsZero() {
			when = d.StartedAt
		}
		rows = append(rows, deploymentRow{
			ID:     d.ID,
			Number: d.Number,
			Host:   host,
			Kind:   d.Kind,
			Status: d.Status,
			Commit: shortCommit(d.Commit),
			When:   when,
		})
	}
	return rows
}

// shortCommit is the seven characters a person reads a commit by.
func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
