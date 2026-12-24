package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

const variableColumns = `id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at`

// SetVariable writes a variable, replacing whatever that scope already held
// under the name. The value is encrypted here and nowhere else: there is one
// write path, so no row can be stored in clear by taking a different one.
//
// The returned Variable has a secret's value already replaced by
// [model.Redacted] -- see ListVariables.
func (o *OrgStore) SetVariable(ctx context.Context, v model.Variable) (model.Variable, error) {
	if !v.Scope.Valid() {
		return model.Variable{}, model.Refused(fmt.Errorf("store: %q is not a variable scope", v.Scope))
	}
	if v.Scope == model.OrganizationScope {
		v.ScopeID = ""
	} else if v.ScopeID == "" {
		return model.Variable{}, model.Refused(fmt.Errorf("store: a %s variable needs the %s it is set on", v.Scope, v.Scope))
	}
	if !model.ValidVariableName(v.Name) {
		return model.Variable{}, model.Refused(fmt.Errorf("store: %q is not a variable name", v.Name))
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, v.Value)
	if err != nil {
		return model.Variable{}, err
	}
	id, err := o.freeID(ctx, countVariable)
	if err != nil {
		return model.Variable{}, err
	}
	v.OrgID = o.orgID
	now := o.st.now()
	// ON CONFLICT is what makes `var set` idempotent and an import
	// re-runnable. The id is kept on an update -- whatever already points at
	// this variable still does -- so the rolled id above is spent only when
	// the row is new.
	const q = `INSERT INTO variables
		(id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)
		ON CONFLICT (org_id, scope, scope_id, name) DO UPDATE
		SET value_ciphertext = EXCLUDED.value_ciphertext,
		    secret = EXCLUDED.secret,
		    build_time = EXCLUDED.build_time,
		    updated_at = EXCLUDED.updated_at
		RETURNING ` + variableColumns
	var stored model.Variable
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		stored, err = o.scanVariable(tx.QueryRow(ctx, q, id, o.orgID, string(v.Scope), v.ScopeID,
			v.Name, sealed, v.Secret, v.BuildTime, now))
		return err
	})
	if err != nil {
		return model.Variable{}, fmt.Errorf("store: set variable %q: %w", v.Name, err)
	}
	return stored, nil
}

// VariableFilter narrows a variable listing to one scope. An empty Scope is
// every scope, and ScopeID is meaningful only beside one.
type VariableFilter struct {
	Scope   model.VariableScope
	ScopeID string
}

// ListVariables returns the organization's variables, sorted by scope and
// then by name, with every secret's value replaced by [model.Redacted].
//
// This is the read the API, MCP and the dashboard all use, and it cannot
// return a secret however it is called. [OrgStore.ResolveVariables] is the
// one method in this package that does.
func (o *OrgStore) ListVariables(ctx context.Context, f VariableFilter) ([]model.Variable, error) {
	vars := make([]model.Variable, 0)
	const q = `SELECT ` + variableColumns + ` FROM variables
		WHERE org_id = $1 AND ($2 = '' OR scope = $2) AND ($3 = '' OR scope_id = $3)
		ORDER BY scope, scope_id, name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, string(f.Scope), f.ScopeID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			v, err := o.scanVariable(rows)
			if err != nil {
				return err
			}
			vars = append(vars, v)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list variables: %w", err)
	}
	return vars, nil
}

// VariableByID returns one variable, its value redacted if it is a secret.
func (o *OrgStore) VariableByID(ctx context.Context, id string) (model.Variable, error) {
	var v model.Variable
	const q = `SELECT ` + variableColumns + ` FROM variables WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		v, err = o.scanVariable(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Variable{}, fmt.Errorf("store: variable %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Variable{}, fmt.Errorf("store: variable %q: %w", id, err)
	}
	return v, nil
}

// DeleteVariable removes one variable by id.
func (o *OrgStore) DeleteVariable(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete variable %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM variables WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// ResolveVariables returns everything that applies to one application, the
// four scopes merged: organization, then project, then environment, then the
// application itself, each overriding the last.
//
// **This is the only method in this package that returns a secret's value.**
// It is what a deploy injects, and nothing that answers a request calls it
// without redacting afterwards.
//
// An application id that names nothing yields an empty result rather than
// ErrNotFound: whoever calls has resolved the application already, which is
// how they came by the id.
func (o *OrgStore) ResolveVariables(ctx context.Context, appID string) ([]model.ResolvedVariable, error) {
	return o.resolveVariables(ctx, appID, false)
}

// ResolvePreviewVariables is ResolveVariables for a preview's application: the organization and project scopes are
// left out, so a preview is given the preview environment's values and its own and nothing a production secret
// set higher up would hand it.
func (o *OrgStore) ResolvePreviewVariables(ctx context.Context, appID string) ([]model.ResolvedVariable, error) {
	return o.resolveVariables(ctx, appID, true)
}

func (o *OrgStore) resolveVariables(ctx context.Context, appID string, preview bool) ([]model.ResolvedVariable, error) {
	// One round trip for all four scopes: the join names the application once
	// and each disjunct picks the rows of one scope out of it.
	const q = `SELECT v.scope, v.scope_id, v.name, v.value_ciphertext, v.secret, v.build_time
		FROM variables v JOIN applications a ON a.org_id = v.org_id
		WHERE v.org_id = $1 AND a.id = $2
		  AND ( (v.scope = 'organization' AND NOT $3)
		     OR (v.scope = 'project'     AND v.scope_id = a.project_id AND NOT $3)
		     OR (v.scope = 'environment' AND v.scope_id = a.environment_id)
		     OR (v.scope = 'application' AND v.scope_id = a.id) )`
	byName := make(map[string]model.ResolvedVariable)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, appID, preview)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r model.ResolvedVariable
			var scope string
			var sealed []byte
			if err := rows.Scan(&scope, &r.ScopeID, &r.Name, &sealed, &r.Secret, &r.BuildTime); err != nil {
				return err
			}
			r.Scope = model.VariableScope(scope)
			value, err := openValue(o.st.secretsKey, o.orgID, sealed)
			if err != nil {
				return err
			}
			r.Value = value
			// Rows arrive in no particular order, so the winner is decided by
			// comparing precedence rather than by letting the last row land.
			if held, ok := byName[r.Name]; ok && held.Scope.Precedence() > r.Scope.Precedence() {
				continue
			}
			byName[r.Name] = r
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: resolve variables for application %q: %w", appID, err)
	}
	return sortedByName(byName), nil
}

// sortedByName flattens the merge in name order, which is the order a .env
// file and a listing both want.
func sortedByName(byName map[string]model.ResolvedVariable) []model.ResolvedVariable {
	out := make([]model.ResolvedVariable, 0, len(byName))
	for _, r := range byName {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b model.ResolvedVariable) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// deleteVariablesUnderProject removes the variables of a project, of its
// environments and of its applications. It runs inside the transaction that
// deletes the project, before the cascade takes the rows it reads from.
func deleteVariablesUnderProject(ctx context.Context, tx pgx.Tx, orgID, projectID string) error {
	const q = `DELETE FROM variables WHERE org_id = $1 AND (
		(scope = 'project' AND scope_id = $2)
		OR (scope = 'environment' AND scope_id IN (SELECT id FROM environments WHERE org_id = $1 AND project_id = $2))
		OR (scope = 'application' AND scope_id IN (SELECT id FROM applications WHERE org_id = $1 AND project_id = $2)))`
	_, err := tx.Exec(ctx, q, orgID, projectID)
	return err
}

// deleteVariablesUnderEnvironment is the same for one environment and its
// applications.
func deleteVariablesUnderEnvironment(ctx context.Context, tx pgx.Tx, orgID, environmentID string) error {
	const q = `DELETE FROM variables WHERE org_id = $1 AND (
		(scope = 'environment' AND scope_id = $2)
		OR (scope = 'application' AND scope_id IN (SELECT id FROM applications WHERE org_id = $1 AND environment_id = $2)))`
	_, err := tx.Exec(ctx, q, orgID, environmentID)
	return err
}

// CountVariablesAcrossOrganizations counts every variable on the hub. It is
// what the hub asks at startup: a database holding one of these and no
// configured key is a hub that would answer every variable read with a
// failure, which is better said once at the door.
func (a *AcrossStore) CountVariablesAcrossOrganizations(ctx context.Context) (int, error) {
	var n int
	err := a.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM variables`).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count variables: %w", err)
	}
	return n, nil
}

// scanVariable reads one row of variableColumns, decrypting the value and
// redacting it if the row is a secret. Decryption happens for a secret too:
// a row that cannot be opened is a real failure -- the wrong key, or a row
// from another organization -- and hiding it behind the redaction would turn
// a misconfigured hub into one that quietly reports every secret as present.
func (o *OrgStore) scanVariable(sc scanner) (model.Variable, error) {
	var v model.Variable
	var scope string
	var sealed []byte
	err := sc.Scan(&v.ID, &v.OrgID, &scope, &v.ScopeID, &v.Name, &sealed,
		&v.Secret, &v.BuildTime, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return model.Variable{}, err
	}
	v.Scope = model.VariableScope(scope)
	value, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return model.Variable{}, err
	}
	if v.Secret {
		v.Value = model.Redacted
	} else {
		v.Value = value
	}
	return v, nil
}
