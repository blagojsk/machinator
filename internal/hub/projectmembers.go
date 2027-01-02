package hub

import (
	"context"
	"fmt"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// ProjectMembers lists the organization's grants, or one project's when project is not empty. Managing access is for
// a principal that reaches every project, whatever its scopes.
func (s *Service) ProjectMembers(ctx context.Context, p model.Principal, project string) ([]model.ProjectMember, error) {
	if err := requireOwnerOrAdmin(p); err != nil {
		return nil, err
	}
	projectID := ""
	if project != "" {
		resolved, err := s.ResolveProject(ctx, p, project)
		if err != nil {
			return nil, err
		}
		projectID = resolved.ID
	}
	return s.org(p).Grants(ctx, projectID)
}

// GrantProjectAccess gives a member of the organization a role on a project, replacing the one they held there, and
// records who did. user is an email or a user id. created is false when a role was replaced.
func (s *Service) GrantProjectAccess(ctx context.Context, p model.Principal, project, user string,
	role model.Role) (grant model.ProjectMember, created bool, err error) {
	if err := requireOwnerOrAdmin(p); err != nil {
		return model.ProjectMember{}, false, err
	}
	if err := model.GrantRole(role); err != nil {
		return model.ProjectMember{}, false, err
	}
	resolved, err := s.ResolveProject(ctx, p, project)
	if err != nil {
		return model.ProjectMember{}, false, err
	}
	member, err := s.st.MemberByEmailOrID(ctx, p.OrgID, user)
	if err != nil {
		return model.ProjectMember{}, false, err
	}
	grant, created, err = s.org(p).SetGrant(ctx, resolved.ID, member.ID, role)
	if err != nil {
		return model.ProjectMember{}, false, err
	}
	s.action(ctx, p, resolved.Name, fmt.Sprintf("granted %s on %s to %s", role, resolved.Name, member.Email))
	return grant, created, nil
}

// RevokeProjectAccess removes a member's grant on a project and records who did. A grant that is not there is
// store.ErrNotFound.
func (s *Service) RevokeProjectAccess(ctx context.Context, p model.Principal, project, user string) error {
	if err := requireOwnerOrAdmin(p); err != nil {
		return err
	}
	resolved, err := s.ResolveProject(ctx, p, project)
	if err != nil {
		return err
	}
	member, err := s.st.MemberByEmailOrID(ctx, p.OrgID, user)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteGrant(ctx, resolved.ID, member.ID); err != nil {
		return err
	}
	s.action(ctx, p, resolved.Name, fmt.Sprintf("revoked access to %s from %s", resolved.Name, member.Email))
	return nil
}

// MemberRow is one member of the organization with the role they hold and the projects they hold a grant on.
type MemberRow struct {
	User   model.User
	Role   model.Role
	Grants []model.ProjectMember
}

// Members lists the organization's members with their grants, for the page that manages access.
func (s *Service) Members(ctx context.Context, p model.Principal) ([]MemberRow, error) {
	if err := requireOwnerOrAdmin(p); err != nil {
		return nil, err
	}
	members, err := s.st.OrganizationMembers(ctx, p.OrgID)
	if err != nil {
		return nil, err
	}
	grants, err := s.org(p).Grants(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]MemberRow, 0, len(members))
	for _, m := range members {
		row := MemberRow{User: m.User, Role: m.Role, Grants: []model.ProjectMember{}}
		for _, g := range grants {
			if g.UserID == m.User.ID {
				row.Grants = append(row.Grants, g)
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// PublicURL is the hub's own externally reachable address, or "" when none was configured.
func (s *Service) PublicURL() string { return s.publicURL }
