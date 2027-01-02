package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const projectMemberColumns = `pm.project_id, p.name, pm.user_id, u.email, pm.role, pm.created_at`

const projectMemberFrom = ` FROM project_members pm
	JOIN projects p ON p.id = pm.project_id
	JOIN users u ON u.id = pm.user_id`

// SetGrant gives a member of the organization a role on a project, replacing the role they held there. created
// reports whether a grant was made rather than replaced. A project or a user that is not the organization's own is
// [ErrNotFound].
func (o *OrgStore) SetGrant(ctx context.Context, projectID, userID string, role model.Role) (model.ProjectMember, bool, error) {
	if err := model.GrantRole(role); err != nil {
		return model.ProjectMember{}, false, fmt.Errorf("store: grant: %w", err)
	}
	var grant model.ProjectMember
	var created bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		var found int
		const known = `SELECT (SELECT COUNT(*) FROM projects WHERE org_id = $1 AND id = $2)
			+ (SELECT COUNT(*) FROM memberships WHERE org_id = $1 AND user_id = $3) * 2`
		if err := tx.QueryRow(ctx, known, o.orgID, projectID, userID).Scan(&found); err != nil {
			return err
		}
		if found != 3 {
			return ErrNotFound
		}
		// xmax is zero on a row this statement inserted and not on one it updated.
		const upsert = `INSERT INTO project_members (org_id, project_id, user_id, role, created_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role
			RETURNING (xmax = 0)`
		if err := tx.QueryRow(ctx, upsert, o.orgID, projectID, userID, string(role), o.st.now()).Scan(&created); err != nil {
			return err
		}
		var err error
		grant, err = scanProjectMember(tx.QueryRow(ctx,
			`SELECT `+projectMemberColumns+projectMemberFrom+` WHERE pm.org_id = $1 AND pm.project_id = $2 AND pm.user_id = $3`,
			o.orgID, projectID, userID))
		return err
	})
	if notFound(err) {
		err = ErrNotFound
	}
	if err != nil {
		return model.ProjectMember{}, false, fmt.Errorf("store: grant %s on project %s: %w", userID, projectID, err)
	}
	return grant, created, nil
}

// DeleteGrant removes a member's grant on a project. A grant that is not there is [ErrNotFound].
func (o *OrgStore) DeleteGrant(ctx context.Context, projectID, userID string) error {
	subject := fmt.Sprintf("store: revoke %s on project %s", userID, projectID)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `DELETE FROM project_members WHERE org_id = $1 AND project_id = $2 AND user_id = $3`
		tag, err := tx.Exec(ctx, q, o.orgID, projectID, userID)
		return tag.RowsAffected(), err
	})
}

// Grants returns the organization's grants, sorted by project and then email; projectID narrows them to one project
// when it is not empty. The result is never nil.
func (o *OrgStore) Grants(ctx context.Context, projectID string) ([]model.ProjectMember, error) {
	return o.grantsWhere(ctx, `AND ($2 = '' OR pm.project_id = $2)`, projectID)
}

// GrantsForMember returns the grants one member holds in the organization, in one read on the (org_id, user_id)
// index.
func (o *OrgStore) GrantsForMember(ctx context.Context, userID string) ([]model.ProjectMember, error) {
	return o.grantsWhere(ctx, `AND pm.user_id = $2`, userID)
}

func (o *OrgStore) grantsWhere(ctx context.Context, where, arg string) ([]model.ProjectMember, error) {
	grants := make([]model.ProjectMember, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		q := `SELECT ` + projectMemberColumns + projectMemberFrom + ` WHERE pm.org_id = $1 ` + where + ` ORDER BY p.name, u.email`
		rows, err := tx.Query(ctx, q, o.orgID, arg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			g, err := scanProjectMember(rows)
			if err != nil {
				return err
			}
			grants = append(grants, g)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list grants: %w", err)
	}
	return grants, nil
}

func scanProjectMember(sc scanner) (model.ProjectMember, error) {
	var g model.ProjectMember
	var role string
	if err := sc.Scan(&g.ProjectID, &g.Project, &g.UserID, &g.Email, &role, &g.CreatedAt); err != nil {
		return model.ProjectMember{}, err
	}
	g.Role = model.Role(role)
	return g, nil
}
