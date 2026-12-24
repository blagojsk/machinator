package hub

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// ErrInvalidEnv is returned when an imported .env body has a line that is
// neither blank, nor a comment, nor NAME=value. It is a sentinel because the
// API answers it with 400 and a model reading a tool error can act on it.
var ErrInvalidEnv = errors.New("invalid env line")

// Variables returns the organization's variables, every secret's value
// already replaced by [model.Redacted]. There is no unredacted read here:
// [Service.ResolvedVariables] is the only method that returns a secret, and
// nothing that answers a request calls it without redacting after.
func (s *Service) Variables(ctx context.Context, p model.Principal, f store.VariableFilter) ([]model.Variable, error) {
	vars, err := s.org(p).ListVariables(ctx, f)
	if err != nil || p.Reach.All() {
		return vars, err
	}
	var envs, apps map[string]string
	kept := make([]model.Variable, 0, len(vars))
	for _, v := range vars {
		var project string
		switch v.Scope {
		case model.OrganizationScope:
			kept = append(kept, v)
			continue
		case model.ProjectScope:
			project = v.ScopeID
		case model.EnvironmentScope:
			if envs == nil {
				all, err := s.org(p).ListEnvironments(ctx, "")
				if err != nil {
					return nil, err
				}
				envs = make(map[string]string, len(all))
				for _, env := range all {
					envs[env.ID] = env.ProjectID
				}
			}
			project = envs[v.ScopeID]
		case model.ApplicationScope:
			if apps == nil {
				if apps, err = s.applicationProjects(ctx, p); err != nil {
					return nil, err
				}
			}
			project = apps[v.ScopeID]
		}
		if p.Reach.Reaches(project) {
			kept = append(kept, v)
		}
	}
	return kept, nil
}

// SetVariable writes one variable and records who wrote it. The event names
// the variable, never its value: an event log a secret leaks into is a
// second copy of the secret in clear.
func (s *Service) SetVariable(ctx context.Context, p model.Principal, v model.Variable) (model.Variable, error) {
	if err := s.checkVariableScope(ctx, p, v.Scope, v.ScopeID); err != nil {
		return model.Variable{}, err
	}
	stored, err := s.storeVariable(ctx, p, v)
	if err != nil {
		return model.Variable{}, err
	}
	s.action(ctx, p, stored.Name,
		fmt.Sprintf("%s %s set at %s scope by %s", kindOfVariable(stored), stored.Name, stored.Scope, p.Actor()))
	return stored, nil
}

// storeVariable is the one place a Service stores a variable: it refuses a build-time name docker reads for itself
// and then writes.
func (s *Service) storeVariable(ctx context.Context, p model.Principal, v model.Variable) (model.Variable, error) {
	if v.BuildTime {
		if err := checkBuildTimeName(v.Name); err != nil {
			return model.Variable{}, err
		}
	}
	return s.org(p).SetVariable(ctx, v)
}

// checkBuildTimeName refuses the names that are refused whatever the agent's Docker is; the proxy names are the
// agent's to refuse, since only it knows its DOCKER_HOST.
func checkBuildTimeName(name string) error {
	if err := model.CheckBuildVariable(name, false); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnv, err)
	}
	return nil
}

// DeleteVariable removes one variable by id and records who removed it.
func (s *Service) DeleteVariable(ctx context.Context, p model.Principal, id string) error {
	v, err := s.org(p).VariableByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.checkVariableScope(ctx, p, v.Scope, v.ScopeID); err != nil {
		return err
	}
	if err := s.org(p).DeleteVariable(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, v.Name,
		fmt.Sprintf("%s %s removed from %s scope by %s", kindOfVariable(v), v.Name, v.Scope, p.Actor()))
	return nil
}

// ImportVariables sets everything a .env-style body names, at one scope. It
// is one event and not one per line: an import is a single act, and fifty
// events would bury the rest of the log to say so.
func (s *Service) ImportVariables(ctx context.Context, p model.Principal, scope model.VariableScope, scopeID, body string, secret, buildTime bool) ([]model.Variable, error) {
	pairs, err := ParseEnv(body)
	if err != nil {
		return nil, err
	}
	if err := s.checkVariableScope(ctx, p, scope, scopeID); err != nil {
		return nil, err
	}
	if buildTime {
		for _, pair := range pairs {
			if err := checkBuildTimeName(pair.Name); err != nil {
				return nil, err
			}
		}
	}
	out := make([]model.Variable, 0, len(pairs))
	for _, pair := range pairs {
		stored, err := s.storeVariable(ctx, p, model.Variable{
			Scope: scope, ScopeID: scopeID, Name: pair.Name, Value: pair.Value,
			Secret: secret, BuildTime: buildTime,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, stored)
	}
	s.action(ctx, p, string(scope),
		fmt.Sprintf("%d variables imported at %s scope by %s", len(out), scope, p.Actor()))
	return out, nil
}

// ResolvedVariables returns everything that applies to one application: the
// organization, project, environment and application scopes merged in that
// order, and then the connection URL of every managed database in the
// application's environment -- see "Databases and backups".
//
// **It returns secrets in clear.** It is what a deploy injects, and the one
// method in the service that does; every caller that answers a request
// redacts what it gets back.
func (s *Service) ResolvedVariables(ctx context.Context, p model.Principal, appID string) ([]model.ResolvedVariable, error) {
	// The application is read first so that an id naming nothing -- or
	// another organization's application -- is not found, rather than an
	// empty set of variables that reads as "this application has none".
	app, err := s.org(p).ApplicationByID(ctx, appID)
	if err == nil {
		err = reaches(p, app.ProjectID)
	}
	if err != nil {
		return nil, err
	}
	return s.resolveVariables(ctx, s.org(p), app)
}

// Redact replaces every secret's value with [model.Redacted]. Everything that
// answers a request calls it on what ResolvedVariables returned; a deploy is
// what does not.
func Redact(resolved []model.ResolvedVariable) []model.ResolvedVariable {
	out := make([]model.ResolvedVariable, len(resolved))
	copy(out, resolved)
	for i := range out {
		if out[i].Secret {
			out[i].Value = model.Redacted
		}
	}
	return out
}

// checkVariableScope makes sure the thing a variable is being attached to
// exists inside this organization. Without it a typo would create a variable
// nothing ever resolves, and a scope id from another organization would be
// stored rather than refused.
//
// It is also the write gate: an organization-scope variable is injected into every project's deploys, so writing one
// needs a reach of everything, and any other scope needs the principal to operate in its project.
func (s *Service) checkVariableScope(ctx context.Context, p model.Principal, scope model.VariableScope, scopeID string) error {
	switch scope {
	case model.OrganizationScope:
		return requireEveryProject(p)
	case model.ProjectScope:
		if _, err := s.org(p).ProjectByID(ctx, scopeID); err != nil {
			return err
		}
		return mayOperate(p, scopeID)
	case model.EnvironmentScope:
		return s.mayOperateEnvironment(ctx, p, scopeID)
	case model.ApplicationScope:
		return s.mayOperateApplication(ctx, p, scopeID)
	}
	return model.Refused(fmt.Errorf("%q is not a variable scope", scope))
}

// kindOfVariable is the word an event uses for one, so a reader of the log
// can tell a secret from an ordinary variable without the value being there
// to show them.
func kindOfVariable(v model.Variable) string {
	if v.Secret {
		return "secret"
	}
	return "variable"
}

// EnvPair is one NAME=value from an imported body.
type EnvPair struct {
	Name  string
	Value string
}

// ParseEnv reads a .env-style body: NAME=value lines, blank lines and
// comments ignored, an optional `export ` prefix dropped, and a value
// optionally quoted.
//
// Single quotes are literal, as a shell's are. Double quotes take \n, \r, \t,
// \\ and \" and nothing else -- a lone backslash before anything else stays a
// backslash, because a password with one in it is more common than an escape
// nobody meant. An unquoted value is trimmed and loses a trailing ` #comment`;
// inside quotes a # is part of the value.
func ParseEnv(body string) ([]EnvPair, error) {
	pairs := make([]EnvPair, 0)
	for i, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%w: line %d: %q is not NAME=value", ErrInvalidEnv, i+1, line)
		}
		name = strings.TrimSpace(name)
		if !model.ValidVariableName(name) {
			return nil, fmt.Errorf("%w: line %d: %q is not a variable name", ErrInvalidEnv, i+1, name)
		}
		parsed, err := parseEnvValue(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("%w: line %d: %v", ErrInvalidEnv, i+1, err)
		}
		pairs = append(pairs, EnvPair{Name: name, Value: parsed})
	}
	return pairs, nil
}

// parseEnvValue unquotes one value.
func parseEnvValue(value string) (string, error) {
	switch {
	case len(value) >= 2 && value[0] == '\'' && strings.HasSuffix(value, "'"):
		return value[1 : len(value)-1], nil
	case len(value) >= 2 && value[0] == '"' && strings.HasSuffix(value, `"`):
		return unescape(value[1 : len(value)-1]), nil
	case strings.HasPrefix(value, `'`) || strings.HasPrefix(value, `"`):
		return "", fmt.Errorf("unterminated quote in %q", value)
	}
	// An unquoted value ends at a comment that follows whitespace. `a#b` is
	// one value; `a #b` is `a`.
	if at := strings.Index(value, " #"); at >= 0 {
		value = value[:at]
	}
	if at := strings.Index(value, "\t#"); at >= 0 {
		value = value[:at]
	}
	return strings.TrimSpace(value), nil
}

// unescape resolves the five escapes a double-quoted value understands and
// leaves every other backslash alone.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i == len(s)-1 {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// ParseBool reads the true/false a query parameter or a flag carries,
// treating an empty string as def. It is here rather than in the API because
// the import endpoint and the CLI both read the same two flags.
func ParseBool(s string, def bool) (bool, error) {
	if strings.TrimSpace(s) == "" {
		return def, nil
	}
	return strconv.ParseBool(strings.TrimSpace(s))
}
