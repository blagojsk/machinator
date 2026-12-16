package model

import (
	"regexp"
	"strings"
	"time"
)

// VariableScope is the level a variable is set at. The four are ordered:
// resolution walks them widest first and a later one overrides what an
// earlier one set.
type VariableScope string

const (
	OrganizationScope VariableScope = "organization"
	ProjectScope      VariableScope = "project"
	EnvironmentScope  VariableScope = "environment"
	ApplicationScope  VariableScope = "application"
)

// VariableScopes is every scope, widest first -- which is exactly the order
// resolution applies them in, so the slice is the rule rather than a list
// that happens to agree with it.
var VariableScopes = []VariableScope{OrganizationScope, ProjectScope, EnvironmentScope, ApplicationScope}

// Valid reports whether s is one of the four scopes.
func (s VariableScope) Valid() bool {
	for _, known := range VariableScopes {
		if s == known {
			return true
		}
	}
	return false
}

// Precedence is how strongly a scope binds: the higher number wins when two
// scopes set the same name. It is the index in VariableScopes, named so a
// caller comparing two scopes says what it means.
func (s VariableScope) Precedence() int {
	for i, known := range VariableScopes {
		if s == known {
			return i
		}
	}
	return -1
}

// Redacted is what a secret's value reads as everywhere a person or a model
// can see it: the API, MCP and the dashboard. The real value leaves the hub
// in exactly one place, the resolution a deploy injects.
const Redacted = "<secret>"

// Variable is one name and value, set at one scope. Every value is encrypted
// at rest whether or not Secret is set; Secret decides only whether the value
// is ever shown again.
type Variable struct {
	ID    string        `json:"id"`
	OrgID string        `json:"org_id"`
	Scope VariableScope `json:"scope"`
	// ScopeID is the project, environment or application the variable is set
	// on, and "" for the organization scope -- the organization is already
	// the row's own org_id.
	ScopeID string `json:"scope_id"`
	Name    string `json:"name"`
	// Value is [Redacted] whenever Secret is true. Nothing that returns a
	// Variable returns a secret's real value.
	Value     string    `json:"value"`
	Secret    bool      `json:"secret"`
	BuildTime bool      `json:"build_time"` // needed while building, not only while running
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ResolvedVariable is one variable as it applies to one application, after
// the organization, project, environment and application scopes have been
// merged. Scope and ScopeID name the row that won, so a caller can see where
// a value came from without asking again.
type ResolvedVariable struct {
	Name      string        `json:"name"`
	Value     string        `json:"value"`
	Secret    bool          `json:"secret"`
	BuildTime bool          `json:"build_time"`
	Scope     VariableScope `json:"scope"`
	ScopeID   string        `json:"scope_id"`
}

// The shape a variable name has everywhere it is used: the environment
// variable it will become. Anything else is rejected rather than mangled into
// something a shell would accept.
var variableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// ValidVariableName reports whether s can be an environment variable name.
func ValidVariableName(s string) bool {
	return variableNamePattern.MatchString(s)
}

// The rules that refuse a build-time variable's name, which [BuildVariableError.Rule] names.
const (
	RuleDockerName    = "a name docker reads"
	RuleDockerPrefix  = "a prefix docker reads"
	RuleRuntimeName   = "a name the shell or the runtime reads"
	RuleProxyRemoteHD = "a proxy name, with a docker host that is not a unix socket"
)

var (
	dockerNames = map[string]bool{
		"PATH": true, "HOME": true, "DOCKER_HOST": true, "DOCKER_CONFIG": true, "DOCKER_CONTEXT": true,
		"DOCKER_CERT_PATH": true, "DOCKER_TLS_VERIFY": true, "TMPDIR": true,
	}
	dockerPrefixes = []string{"DOCKER_", "BUILDKIT_", "BUILDX_", "COMPOSE_", "LD_", "SSL_", "XDG_", "GIT_"}
	runtimeNames   = map[string]bool{
		"GODEBUG": true, "USER": true, "SHELL": true, "ENV": true, "BASH_ENV": true, "IFS": true, "NO_COLOR": true,
	}
	proxyNames = map[string]bool{"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true, "FTP_PROXY": true}
)

// BuildVariableError is the refusal of a name that cannot be a build-time variable because docker reads it for
// itself.
type BuildVariableError struct {
	Name string
	Rule string
}

// Error names the variable and never its value.
func (e *BuildVariableError) Error() string {
	return "build variable " + e.Name + " is read by docker itself and cannot be build-time"
}

// RemoteDockerHost reports whether a DOCKER_HOST value reaches Docker over anything but a unix socket.
func RemoteDockerHost(host string) bool {
	return host != "" && !strings.HasPrefix(host, "unix://")
}

// CheckBuildVariable returns a [*BuildVariableError] when docker would read name for itself. The proxy names are
// refused only when remoteDocker is set, which only the agent can know: the hub passes false.
func CheckBuildVariable(name string, remoteDocker bool) error {
	switch {
	case dockerNames[name]:
		return &BuildVariableError{Name: name, Rule: RuleDockerName}
	case runtimeNames[name]:
		return &BuildVariableError{Name: name, Rule: RuleRuntimeName}
	}
	for _, prefix := range dockerPrefixes {
		if strings.HasPrefix(name, prefix) {
			return &BuildVariableError{Name: name, Rule: RuleDockerPrefix}
		}
	}
	if remoteDocker && proxyNames[strings.ToUpper(name)] {
		return &BuildVariableError{Name: name, Rule: RuleProxyRemoteHD}
	}
	return nil
}
