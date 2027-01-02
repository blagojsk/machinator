package web

import (
	"errors"
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// membersPage is what /settings/members renders.
type membersPage struct {
	page
	Members     []hub.MemberRow
	Projects    []model.Project
	Invitations []model.Invitation
	Roles       []model.Role
	Link        string // an invitation's link, shown once
	Invited     string
	Delivery    string // "sent to <email>" or "not sent: <reason>", above the link
	Error       string
}

// requireManager wraps a handler of the members page: only an owner or an admin reaches it, with the plain 403.
func (s *server) requireManager(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if role := viewerFrom(r.Context()).Role; role != model.RoleOwner && role != model.RoleAdmin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// renderMembers draws the page, with the link of an invitation just created when there is one.
func (s *server) renderMembers(w http.ResponseWriter, r *http.Request, status int, link, invited, delivery, problem string) {
	viewer := viewerFrom(r.Context())
	p := viewer.Principal()
	members, err := s.svc.Members(r.Context(), p)
	if err != nil {
		s.serverError(w, err)
		return
	}
	projects, err := s.svc.ListProjects(r.Context(), p)
	if err != nil {
		s.serverError(w, err)
		return
	}
	invitations, err := s.svc.Invitations(r.Context(), p)
	if err != nil {
		s.serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderStatus(w, status, "members", membersPage{
		page: page{Nav: "members", Version: s.version, Viewer: viewer}, Members: members, Projects: projects,
		Invitations: invitations, Roles: []model.Role{model.RoleAdmin, model.RoleOperator, model.RoleViewer},
		Link: link, Invited: invited, Delivery: delivery, Error: problem,
	})
}

// handleMembers serves GET /settings/members.
func (s *server) handleMembers(w http.ResponseWriter, r *http.Request) {
	s.renderMembers(w, r, http.StatusOK, "", "", "", "")
}

// membersError answers what a write of the page refused.
func (s *server) membersError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "member")
	case errors.Is(err, hub.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, hub.ErrInvalidInvitation), errors.Is(err, model.ErrInvalidGrantRole):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		s.serverError(w, err)
	}
}

// handleGrant serves POST /settings/members/{user}/projects.
func (s *server) handleGrant(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if _, _, err := s.svc.GrantProjectAccess(r.Context(), viewerFrom(r.Context()).Principal(),
		r.PostFormValue("project"), r.PathValue("user"), model.Role(r.PostFormValue("role"))); err != nil {
		s.membersError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/members", http.StatusSeeOther)
}

// handleRevoke serves POST /settings/members/{user}/projects/{project}/revoke.
func (s *server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.RevokeProjectAccess(r.Context(), viewerFrom(r.Context()).Principal(),
		r.PathValue("project"), r.PathValue("user")); err != nil {
		s.membersError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/members", http.StatusSeeOther)
}

// handleCreateInvitation serves POST /settings/members/invitations and answers with the link, once.
func (s *server) handleCreateInvitation(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	inv, secret, delivery, err := s.svc.CreateInvitation(r.Context(), viewerFrom(r.Context()).Principal(),
		r.PostFormValue("email"), model.Role(r.PostFormValue("role")))
	if err != nil {
		s.membersError(w, err)
		return
	}
	base := s.svc.PublicURL()
	if base == "" {
		scheme := "http"
		if isTLS(r) {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	sentence := "not sent: " + delivery.Reason
	if delivery.Sent {
		sentence = "sent to " + inv.Email
	}
	s.renderMembers(w, r, http.StatusOK, hub.InvitationLink(base, secret), inv.Email, sentence, "")
}

// handleRevokeInvitation serves POST /settings/members/invitations/{id}/revoke.
func (s *server) handleRevokeInvitation(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.RevokeInvitation(r.Context(), viewerFrom(r.Context()).Principal(), r.PathValue("id")); err != nil {
		s.membersError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/members", http.StatusSeeOther)
}
