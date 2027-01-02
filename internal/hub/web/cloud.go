package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// cloudServerRow is one row of the servers table, with its credential
// already resolved to a name -- the template only formats what this struct
// decided.
type cloudServerRow struct {
	model.CloudServer
	CredentialName string
	Placement      string
}

// placementOption is one choice of the provision form's placement select: a project or one of its environments.
type placementOption struct {
	Value, Label string
}

// cloudPage is what "/cloud" renders: every server the organization has
// provisioned, its credentials by name, and -- for a role that may write --
// the form that provisions a new one.
type cloudPage struct {
	page
	CanEdit     bool
	Servers     []cloudServerRow
	Credentials []model.CloudCredential
	Placements  []placementOption

	// What a rejected provision submission echoes back, so a mistake does
	// not cost the visitor everything they had typed.
	Credential string
	Name       string
	Region     string
	Size       string
	Image      string
	Placement  string
	Error      string
}

// handleCloud serves "GET /cloud": every provisioned server, deleted ones
// included, and the credentials a provision form may choose between.
func (s *server) handleCloud(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data, err := s.cloudPageData(ctx, viewerFrom(ctx))
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, "cloud", data)
}

// cloudPageData reads what "/cloud" shows. The hierarchy is read once, for the placement column of every row and
// for the form's select, which offers only the projects the viewer may operate in.
func (s *server) cloudPageData(ctx context.Context, viewer hub.Viewer) (cloudPage, error) {
	principal := viewer.Principal()
	servers, err := s.svc.ListCloudServers(ctx, principal)
	if err != nil {
		return cloudPage{}, err
	}
	creds, err := s.svc.ListCloudCredentials(ctx, principal)
	if err != nil {
		return cloudPage{}, err
	}
	projects, err := s.svc.ListProjects(ctx, principal)
	if err != nil {
		return cloudPage{}, err
	}
	envs, err := s.svc.ListEnvironments(ctx, principal, "")
	if err != nil {
		return cloudPage{}, err
	}
	placements := newPlacementNames(projects, envs)
	options := make([]placementOption, 0)
	for _, project := range projects {
		if !hub.CanOperate(principal, project.ID) {
			continue
		}
		options = append(options, placementOption{Value: project.ID, Label: project.Name})
		for _, env := range envs {
			if env.ProjectID == project.ID {
				options = append(options, placementOption{
					Value: project.ID + "/" + env.ID, Label: project.Name + " / " + env.Name,
				})
			}
		}
	}
	return cloudPage{
		page:        s.newPage(ctx, "cloud", viewer),
		CanEdit:     canOperate(viewer.Role),
		Servers:     newCloudServerRows(servers, creds, placements),
		Credentials: creds,
		Placements:  options,
	}, nil
}

// placementNames is the name of every project and environment the viewer reaches, by id.
type placementNames struct {
	projects, environments map[string]string
}

func newPlacementNames(projects []model.Project, envs []model.Environment) placementNames {
	n := placementNames{
		projects:     make(map[string]string, len(projects)),
		environments: make(map[string]string, len(envs)),
	}
	for _, project := range projects {
		n.projects[project.ID] = project.Name
	}
	for _, env := range envs {
		n.environments[env.ID] = env.Name
	}
	return n
}

// newCloudServerRows resolves each server's credential and placement to names from the lists already read for the
// whole page, rather than a lookup per row.
func newCloudServerRows(servers []model.CloudServer, creds []model.CloudCredential,
	placements placementNames) []cloudServerRow {
	names := make(map[string]string, len(creds))
	for _, c := range creds {
		names[c.ID] = c.Name
	}
	rows := make([]cloudServerRow, 0, len(servers))
	for _, srv := range servers {
		name := names[srv.CredentialID]
		if name == "" {
			name = "-"
		}
		rows = append(rows, cloudServerRow{
			CloudServer: srv, CredentialName: name, Placement: placementLabel(srv, placements),
		})
	}
	return rows
}

// placementLabel is "<project> / <environment>", the project alone, or "-".
func placementLabel(srv model.CloudServer, names placementNames) string {
	project := names.projects[srv.ProjectID]
	if srv.ProjectID == "" || project == "" {
		return "-"
	}
	if env := names.environments[srv.EnvironmentID]; env != "" {
		return project + " / " + env
	}
	return project
}

// handleCreateCloudServer serves "POST /cloud": provision a server on the
// chosen credential. requireOperator has already turned back a viewer
// before this runs.
func (s *server) handleCreateCloudServer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	if err := r.ParseForm(); err != nil {
		s.serverError(w, hub.ErrMonitorOnly)
		return
	}
	req := hub.ProvisionRequest{
		Credential: r.PostFormValue("credential"), Name: r.PostFormValue("name"), Region: r.PostFormValue("region"),
		Size: r.PostFormValue("size"), Image: r.PostFormValue("image"),
	}
	placement := r.PostFormValue("placement")
	req.Project, req.Environment, _ = strings.Cut(placement, "/")

	if _, err := s.svc.ProvisionServer(ctx, viewer.Principal(), req); err != nil {
		echo := cloudPage{
			Credential: req.Credential, Name: req.Name, Region: req.Region, Size: req.Size, Image: req.Image,
			Placement: placement,
		}
		status, sentence, ok := provisionRefusal(err)
		if !ok {
			s.serverError(w, err)
			return
		}
		s.renderCloudError(w, ctx, viewer, status, sentence, echo)
		return
	}
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

// provisionRefusal is the status and sentence shown for a refused submission, and false for a failure that is not
// the visitor's to read. What a project the viewer does not reach and one they may not place into have in common is
// that the page does not say which it was.
func provisionRefusal(err error) (int, string, bool) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusBadRequest, "the credential, project or environment was not found", true
	case errors.Is(err, hub.ErrForbidden):
		return http.StatusBadRequest, "you may not place a server there", true
	case errors.Is(err, hub.ErrMonitorOnly):
		return http.StatusForbidden, err.Error(), true
	case hub.IsProviderOutage(err):
		return http.StatusBadGateway, err.Error(), true
	case hub.IsRefusal(err):
		return http.StatusBadRequest, err.Error(), true
	}
	return 0, "", false
}

// renderCloudError redraws "/cloud" around a refused submission, echoing what was typed next to the sentence that
// refused it.
func (s *server) renderCloudError(w http.ResponseWriter, ctx context.Context, viewer hub.Viewer, status int,
	message string, echo cloudPage) {
	data, err := s.cloudPageData(ctx, viewer)
	if err != nil {
		s.serverError(w, err)
		return
	}
	data.CanEdit = true
	data.Credential, data.Name, data.Region, data.Size, data.Image = echo.Credential, echo.Name, echo.Region, echo.Size,
		echo.Image
	data.Placement = echo.Placement
	data.Error = message
	s.renderStatus(w, status, "cloud", data)
}

// handleRebootCloudServer serves "POST /cloud/{id}/reboot": the confirm-then-reboot button on a running server.
// requireOperator has already turned back a viewer before this runs.
func (s *server) handleRebootCloudServer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	_, err := s.svc.RebootServer(ctx, viewer.Principal(), r.PathValue("id"))
	var providerErr *cloud.Error
	switch {
	case err == nil:
		http.Redirect(w, r, "/cloud", http.StatusSeeOther)
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "cloud server")
	case errors.Is(err, hub.ErrServerNotRunning):
		s.renderCloudError(w, ctx, viewer, http.StatusConflict, err.Error(), cloudPage{})
	case errors.As(err, &providerErr):
		s.renderCloudError(w, ctx, viewer, http.StatusBadGateway, err.Error(), cloudPage{})
	default:
		s.serverError(w, err)
	}
}

// handleDeleteCloudServer serves "POST /cloud/{id}/delete": the confirm-
// then-delete button next to each server. requireOperator has already
// turned back a viewer before this runs.
func (s *server) handleDeleteCloudServer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	if err := s.svc.DeleteServer(ctx, viewer.Principal(), r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "cloud server")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}
