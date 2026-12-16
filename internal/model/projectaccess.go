package model

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// ProjectMember is one grant: one member of an organization holding one role
// on one project. Project and Email are read through the grant's keys.
type ProjectMember struct {
	ProjectID string    `json:"project_id"`
	Project   string    `json:"project"`
	UserID    string    `json:"user_id"`
	Email     string    `json:"email"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// ErrInvalidGrantRole is what GrantRole refuses with.
var ErrInvalidGrantRole = errors.New("not a role a grant can carry")

// GrantRole checks that r may be granted on a project: admin, operator or
// viewer. Owning an organization is not something a project confers.
func GrantRole(r Role) error {
	switch r {
	case RoleAdmin, RoleOperator, RoleViewer:
		return nil
	}
	return fmt.Errorf("%w: %q: use admin, operator or viewer", ErrInvalidGrantRole, r)
}

// roleRank orders the roles, strongest first.
func roleRank(r Role) int {
	for i, known := range Roles {
		if r == known {
			return i
		}
	}
	return len(Roles)
}

// WeakerRole returns the weaker of two roles; an unknown role is the weakest.
func WeakerRole(a, b Role) Role {
	if roleRank(a) >= roleRank(b) {
		return a
	}
	return b
}

// Reach is which projects of an organization a principal may see, and the role
// it acts under in each: everything, or a map from project id to role. The
// zero value reaches nothing, so a principal built without one fails closed.
type Reach struct {
	all      bool
	projects map[string]Role
}

// ReachAll is the reach of a principal that sees every project.
func ReachAll() Reach { return Reach{all: true} }

// ReachProjects is the reach of a principal holding grants: each project id
// maps to the role the principal acts under there, already combined with the
// organization role by [CombineGrants].
func ReachProjects(roles map[string]Role) Reach {
	copied := make(map[string]Role, len(roles))
	for id, role := range roles {
		copied[id] = role
	}
	return Reach{projects: copied}
}

// CombineGrants is the reach of a member holding orgRole and the given grants:
// everything for an owner or an admin, otherwise each granted project at the
// weaker of the organization role and the grant's.
func CombineGrants(orgRole Role, grants map[string]Role) Reach {
	if orgRole == RoleOwner || orgRole == RoleAdmin {
		return ReachAll()
	}
	roles := make(map[string]Role, len(grants))
	for id, grant := range grants {
		roles[id] = WeakerRole(orgRole, grant)
	}
	return ReachProjects(roles)
}

// All reports whether r reaches every project.
func (r Reach) All() bool { return r.all }

// Reaches reports whether r reaches the project.
func (r Reach) Reaches(projectID string) bool {
	if r.all {
		return true
	}
	_, ok := r.projects[projectID]
	return ok
}

// RoleIn is the role r acts under in the project, or "" when it does not reach
// it. A reach of everything holds no ceiling, so it answers owner.
func (r Reach) RoleIn(projectID string) Role {
	if r.all {
		return RoleOwner
	}
	return r.projects[projectID]
}

// ProjectIDs lists the projects a narrowed reach names, sorted; it is empty for
// a reach of everything.
func (r Reach) ProjectIDs() []string {
	ids := make([]string, 0, len(r.projects))
	for id := range r.projects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
