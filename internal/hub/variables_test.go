package hub

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestParseEnv is the whole of what an imported .env body may look like. It
// needs no database, which is why it is a table on its own.
func TestParseEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		want []EnvPair
	}{
		{"one pair", "A=1", []EnvPair{{"A", "1"}}},
		{"blank lines and comments", "\n# a note\nA=1\n\n#B=2\nC=3\n", []EnvPair{{"A", "1"}, {"C", "3"}}},
		{"export prefix", "export A=1", []EnvPair{{"A", "1"}}},
		{"carriage returns", "A=1\r\nB=2\r\n", []EnvPair{{"A", "1"}, {"B", "2"}}},
		{"double quotes keep spaces", `A="two words"`, []EnvPair{{"A", "two words"}}},
		{"single quotes are literal", `A='no \n escape'`, []EnvPair{{"A", `no \n escape`}}},
		{"double quotes escape", `A="line\nbreak"`, []EnvPair{{"A", "line\nbreak"}}},
		{"a backslash that is not an escape stays", `A="c:\path"`, []EnvPair{{"A", `c:\path`}}},
		{"a quoted hash is part of the value", `A="a#b"`, []EnvPair{{"A", "a#b"}}},
		{"an unquoted hash after a space is a comment", "A=1 # why", []EnvPair{{"A", "1"}}},
		{"an unquoted hash without a space is not", "A=a#b", []EnvPair{{"A", "a#b"}}},
		{"an empty value is legal", "A=", []EnvPair{{"A", ""}}},
		{"an equals sign in the value", "A=b=c", []EnvPair{{"A", "b=c"}}},
		{"nothing at all", "\n\n# only comments\n", []EnvPair{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseEnv(tc.body)
			if err != nil {
				t.Fatalf("ParseEnv: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %+v, want %+v", got, tc.want)
				}
			}
		})
	}

	bad := []struct {
		name string
		body string
	}{
		{"no equals sign", "just a line"},
		{"a name a shell would not take", "a-b=1"},
		{"a name starting with a digit", "1A=1"},
		{"an empty name", "=1"},
		{"an unterminated quote", `A="open`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseEnv(tc.body); !errors.Is(err, ErrInvalidEnv) {
				t.Errorf("ParseEnv(%q) = %v, want ErrInvalidEnv", tc.body, err)
			}
		})
	}
}

// TestImportAndResolveThroughService covers the path a deploy will take: an
// import at one scope, an override at a narrower one, and the difference
// between what a deploy gets and what anything else does.
func TestImportAndResolveThroughService(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)
	app, err := f.svc.AddApplication(ctx, f.actor, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	const body = "# the shared settings\nAPI_URL=https://api.example.com\nLOG_LEVEL=info\n"
	imported, err := f.svc.ImportVariables(ctx, f.actor, model.OrganizationScope, "", body, false, false)
	if err != nil {
		t.Fatalf("ImportVariables: %v", err)
	}
	if len(imported) != 2 {
		t.Fatalf("imported %d variables, want 2", len(imported))
	}
	if _, err := f.svc.SetVariable(ctx, f.actor, model.Variable{
		Scope: model.ApplicationScope, ScopeID: app.ID, Name: "LOG_LEVEL", Value: "debug",
	}); err != nil {
		t.Fatalf("SetVariable: %v", err)
	}
	if _, err := f.svc.SetVariable(ctx, f.actor, model.Variable{
		Scope: model.ApplicationScope, ScopeID: app.ID, Name: "TOKEN", Value: "s3cret", Secret: true,
	}); err != nil {
		t.Fatalf("SetVariable: %v", err)
	}

	resolved, err := f.svc.ResolvedVariables(ctx, f.actor, app.ID)
	if err != nil {
		t.Fatalf("ResolvedVariables: %v", err)
	}
	values := map[string]string{}
	for _, r := range resolved {
		values[r.Name] = r.Value
	}

	t.Run("the organization's values are inherited", func(t *testing.T) {
		if values["API_URL"] != "https://api.example.com" {
			t.Errorf("API_URL = %q", values["API_URL"])
		}
	})
	t.Run("the application overrides", func(t *testing.T) {
		if values["LOG_LEVEL"] != "debug" {
			t.Errorf("LOG_LEVEL = %q, want debug", values["LOG_LEVEL"])
		}
	})
	t.Run("a deploy gets the secret in clear", func(t *testing.T) {
		if values["TOKEN"] != "s3cret" {
			t.Errorf("TOKEN = %q, want s3cret", values["TOKEN"])
		}
	})
	t.Run("everything else gets it redacted", func(t *testing.T) {
		for _, r := range Redact(resolved) {
			if r.Name == "TOKEN" && r.Value != model.Redacted {
				t.Errorf("redacted TOKEN = %q, want %q", r.Value, model.Redacted)
			}
			if r.Name == "API_URL" && r.Value != "https://api.example.com" {
				t.Errorf("redaction changed a plain value to %q", r.Value)
			}
		}
	})
	t.Run("the import wrote one event, not one per line", func(t *testing.T) {
		var imports int
		for _, e := range f.actionEvents(t) {
			if strings.Contains(e.Message, "variables imported") {
				imports++
				if !strings.Contains(e.Message, "2 variables") {
					t.Errorf("event %q does not say how many", e.Message)
				}
			}
		}
		if imports != 1 {
			t.Errorf("%d import events, want 1", imports)
		}
	})
}

// TestVariableScopeMustExist: a scope id nothing points at would be a
// variable no application ever resolves.
func TestVariableScopeMustExist(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)
	tests := []struct {
		name  string
		scope model.VariableScope
	}{
		{"project", model.ProjectScope},
		{"environment", model.EnvironmentScope},
		{"application", model.ApplicationScope},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.SetVariable(ctx, f.actor, model.Variable{
				Scope: tc.scope, ScopeID: "nope", Name: "A", Value: "1",
			})
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("SetVariable = %v, want ErrNotFound", err)
			}
		})
	}
}

// TestResolvedVariablesRefusesAnApplicationThatIsNotThere is why the service
// reads the application before resolving: an unknown id must not read as an
// application with no variables.
func TestResolvedVariablesRefusesAnApplicationThatIsNotThere(t *testing.T) {
	t.Parallel()
	f := newProjectFixture(t)
	_, err := f.svc.ResolvedVariables(context.Background(), f.actor, "nope")
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ResolvedVariables = %v, want ErrNotFound", err)
	}
}
