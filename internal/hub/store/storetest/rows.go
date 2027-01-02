package storetest

import (
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Project stores a project of orgID with the two environments every project was created with, production and staging,
// for a test of what reads one: no method of the store makes a project.
func Project(t *testing.T, st *store.Store, orgID, name string) model.Project {
	t.Helper()
	p := model.Project{ID: randomHex(t), OrgID: orgID, Name: name, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	Exec(t, st, `INSERT INTO projects (id, org_id, name, description, created_at) VALUES ($1, $2, $3, '', $4)`,
		p.ID, orgID, name, p.CreatedAt)
	for _, environment := range []string{"production", "staging"} {
		Exec(t, st, `INSERT INTO environments (id, org_id, project_id, name, created_at) VALUES ($1, $2, $3, $4, $5)`,
			randomHex(t), orgID, p.ID, environment, p.CreatedAt)
	}
	return p
}

// Application stores a compose application of a project's environment on the hosts named and returns its id. No method
// of the store makes one.
func Application(t *testing.T, st *store.Store, env model.Environment, name string, hosts ...string) string {
	t.Helper()
	id := randomHex(t)
	if hosts == nil {
		hosts = []string{}
	}
	Exec(t, st, `INSERT INTO applications (id, org_id, project_id, environment_id, name, kind, source, hosts, created_at,
		updated_at) VALUES ($1, $2, $3, $4, $5, 'compose', '{}', $6, now(), now())`,
		id, env.OrgID, env.ProjectID, env.ID, name, hosts)
	return id
}
