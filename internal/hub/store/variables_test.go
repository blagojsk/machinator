package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// variableFixture is a store with a key, one project, one environment and one
// application -- the four scopes a variable can be set at, all present.
type variableFixture struct {
	st      *store.Store
	org     *store.OrgStore
	project model.Project
	env     model.Environment
	app     model.Application
}

func newVariableFixture(t *testing.T) *variableFixture {
	t.Helper()
	ctx := context.Background()
	st, _, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	project, env := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return &variableFixture{st: st, org: org, project: project, env: env, app: app}
}

// TestVariableResolutionOrder is the rule the four scopes exist for: the
// narrower scope wins, whatever order the rows come back in.
func TestVariableResolutionOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newVariableFixture(t)

	// Every scope sets LEVEL, so the winner says which scope won; each also
	// sets a name of its own, so the merge is a union and not a choice.
	set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "LEVEL", Value: "organization"})
	set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "ORG_ONLY", Value: "yes"})
	set(t, f.org, model.Variable{Scope: model.ProjectScope, ScopeID: f.project.ID, Name: "LEVEL", Value: "project"})
	set(t, f.org, model.Variable{Scope: model.EnvironmentScope, ScopeID: f.env.ID, Name: "LEVEL", Value: "environment"})
	set(t, f.org, model.Variable{Scope: model.ApplicationScope, ScopeID: f.app.ID, Name: "LEVEL", Value: "application"})
	set(t, f.org, model.Variable{Scope: model.ApplicationScope, ScopeID: f.app.ID, Name: "TOKEN", Value: "s3cret", Secret: true})

	resolved, err := f.org.ResolveVariables(ctx, f.app.ID)
	if err != nil {
		t.Fatalf("ResolveVariables: %v", err)
	}
	byName := map[string]model.ResolvedVariable{}
	names := make([]string, 0, len(resolved))
	for _, r := range resolved {
		byName[r.Name] = r
		names = append(names, r.Name)
	}

	tests := []struct {
		name  string
		value string
		scope model.VariableScope
	}{
		{"LEVEL", "application", model.ApplicationScope},
		{"ORG_ONLY", "yes", model.OrganizationScope},
		// The one read in the package that returns a secret in clear, which
		// is exactly what a deploy needs of it.
		{"TOKEN", "s3cret", model.ApplicationScope},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := byName[tc.name]
			if !ok {
				t.Fatalf("%s is not in %v", tc.name, names)
			}
			if got.Value != tc.value {
				t.Errorf("value = %q, want %q", got.Value, tc.value)
			}
			if got.Scope != tc.scope {
				t.Errorf("scope = %q, want %q", got.Scope, tc.scope)
			}
		})
	}

	t.Run("sorted by name", func(t *testing.T) {
		want := []string{"LEVEL", "ORG_ONLY", "TOKEN"}
		if len(names) != len(want) {
			t.Fatalf("names = %v, want %v", names, want)
		}
		for i := range want {
			if names[i] != want[i] {
				t.Fatalf("names = %v, want %v", names, want)
			}
		}
	})

	// Narrowing the scopes one at a time shows the fall-back, which is the
	// half of the rule the merge above cannot demonstrate.
	t.Run("falls back when the narrow scope is gone", func(t *testing.T) {
		vars, err := f.org.ListVariables(ctx, store.VariableFilter{Scope: model.ApplicationScope, ScopeID: f.app.ID})
		if err != nil {
			t.Fatalf("ListVariables: %v", err)
		}
		for _, v := range vars {
			if v.Name == "LEVEL" {
				if err := f.org.DeleteVariable(ctx, v.ID); err != nil {
					t.Fatalf("DeleteVariable: %v", err)
				}
			}
		}
		resolved, err := f.org.ResolveVariables(ctx, f.app.ID)
		if err != nil {
			t.Fatalf("ResolveVariables: %v", err)
		}
		for _, r := range resolved {
			if r.Name == "LEVEL" && r.Value != "environment" {
				t.Errorf("LEVEL fell back to %q, want environment", r.Value)
			}
		}
	})
}

func TestSetVariableIsIdempotentAndValidated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newVariableFixture(t)

	first := set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "URL", Value: "one"})
	second := set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "URL", Value: "two"})

	t.Run("the id is kept", func(t *testing.T) {
		if second.ID != first.ID {
			t.Errorf("id changed from %s to %s", first.ID, second.ID)
		}
	})
	t.Run("the value is replaced", func(t *testing.T) {
		if second.Value != "two" {
			t.Errorf("value = %q, want two", second.Value)
		}
	})

	bad := []struct {
		name string
		v    model.Variable
	}{
		{"unknown scope", model.Variable{Scope: "team", ScopeID: "x", Name: "A", Value: "b"}},
		{"scope with no id", model.Variable{Scope: model.ProjectScope, Name: "A", Value: "b"}},
		{"name a shell would not take", model.Variable{Scope: model.OrganizationScope, Name: "a-b", Value: "c"}},
		{"name starting with a digit", model.Variable{Scope: model.OrganizationScope, Name: "1A", Value: "c"}},
		{"empty name", model.Variable{Scope: model.OrganizationScope, Name: "", Value: "c"}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.org.SetVariable(ctx, tc.v); err == nil {
				t.Error("accepted")
			}
		})
	}
}

// TestListVariablesNeverReturnsASecret is the promise the API, MCP and the
// dashboard all rest on.
func TestListVariablesNeverReturnsASecret(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newVariableFixture(t)
	set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "PLAIN", Value: "readable"})
	set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "TOKEN", Value: "s3cret", Secret: true})

	vars, err := f.org.ListVariables(ctx, store.VariableFilter{})
	if err != nil {
		t.Fatalf("ListVariables: %v", err)
	}
	for _, v := range vars {
		switch v.Name {
		case "PLAIN":
			if v.Value != "readable" {
				t.Errorf("PLAIN = %q, want readable", v.Value)
			}
		case "TOKEN":
			if v.Value != model.Redacted {
				t.Errorf("TOKEN = %q, want %q", v.Value, model.Redacted)
			}
		}
	}

	t.Run("by id too", func(t *testing.T) {
		for _, v := range vars {
			got, err := f.org.VariableByID(ctx, v.ID)
			if err != nil {
				t.Fatalf("VariableByID: %v", err)
			}
			if got.Secret && got.Value != model.Redacted {
				t.Errorf("%s = %q, want %q", got.Name, got.Value, model.Redacted)
			}
		}
	})
}

func TestVariableFilterAndCount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newVariableFixture(t)
	set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "A", Value: "1"})
	set(t, f.org, model.Variable{Scope: model.ProjectScope, ScopeID: f.project.ID, Name: "B", Value: "2"})
	set(t, f.org, model.Variable{Scope: model.ApplicationScope, ScopeID: f.app.ID, Name: "C", Value: "3"})

	tests := []struct {
		name   string
		filter store.VariableFilter
		want   int
	}{
		{"everything", store.VariableFilter{}, 3},
		{"organization", store.VariableFilter{Scope: model.OrganizationScope}, 1},
		{"one project", store.VariableFilter{Scope: model.ProjectScope, ScopeID: f.project.ID}, 1},
		{"another project", store.VariableFilter{Scope: model.ProjectScope, ScopeID: "nope"}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vars, err := f.org.ListVariables(ctx, tc.filter)
			if err != nil {
				t.Fatalf("ListVariables: %v", err)
			}
			if len(vars) != tc.want {
				t.Errorf("got %d variables, want %d", len(vars), tc.want)
			}
		})
	}

	t.Run("counted across organizations", func(t *testing.T) {
		n, err := f.st.Across().CountVariablesAcrossOrganizations(ctx)
		if err != nil {
			t.Fatalf("CountVariablesAcrossOrganizations: %v", err)
		}
		if n != 3 {
			t.Errorf("count = %d, want 3", n)
		}
	})
}

func TestVariablesDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newVariableFixture(t)
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := f.st.Org(other.ID)
	mine := set(t, f.org, model.Variable{Scope: model.OrganizationScope, Name: "TOKEN", Value: "s3cret", Secret: true})

	t.Run("not listed", func(t *testing.T) {
		vars, err := b.ListVariables(ctx, store.VariableFilter{})
		if err != nil {
			t.Fatalf("ListVariables: %v", err)
		}
		if len(vars) != 0 {
			t.Errorf("the other organization sees %+v", vars)
		}
	})
	t.Run("not readable by id", func(t *testing.T) {
		if _, err := b.VariableByID(ctx, mine.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("VariableByID = %v, want ErrNotFound", err)
		}
	})
	t.Run("not deletable", func(t *testing.T) {
		if err := b.DeleteVariable(ctx, mine.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteVariable = %v, want ErrNotFound", err)
		}
	})
	t.Run("not resolvable through another organization's application", func(t *testing.T) {
		resolved, err := b.ResolveVariables(ctx, f.app.ID)
		if err != nil {
			t.Fatalf("ResolveVariables: %v", err)
		}
		if len(resolved) != 0 {
			t.Errorf("the other organization resolved %+v", resolved)
		}
	})
}
