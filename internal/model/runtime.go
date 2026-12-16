package model

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// An application's runtime settings are the knobs on the compose file a
// deploy puts on a host: what each service may use, what it publishes, what
// it mounts and how it is checked. They are stored per application and
// rendered into one compose override beside the compose file, so the
// repository's own definition is never edited and a setting removed here
// disappears from the host on the next deploy.
//
// Everything below is validated before it is stored and again before it is
// rendered. A port that does not parse, a volume that is neither an absolute
// path nor a volume name, and a health check given as a shell string are
// refused -- never sanitised.

// RestartPolicy is Docker's own restart vocabulary, and nothing wider: these
// four are what compose accepts, so a fifth would be a value the host would
// reject after the deploy had already started.
type RestartPolicy string

const (
	RestartAlways     RestartPolicy = "always"
	RestartUnlessStop RestartPolicy = "unless-stopped"
	RestartOnFailure  RestartPolicy = "on-failure"
	RestartNo         RestartPolicy = "no"
)

// RestartPolicies is every policy, in the order a picker offers them.
var RestartPolicies = []RestartPolicy{RestartAlways, RestartUnlessStop, RestartOnFailure, RestartNo}

// Valid reports whether p is a known restart policy. The empty policy is
// valid and means "leave whatever the compose file says".
func (p RestartPolicy) Valid() bool {
	if p == "" {
		return true
	}
	for _, known := range RestartPolicies {
		if p == known {
			return true
		}
	}
	return false
}

// Healthcheck is what Docker runs inside the container to decide whether it
// is healthy.
//
// Test is argv and never a shell string: it reaches the container as
// compose's ["CMD", ...] form, so nothing in it is ever word-split, expanded
// or read as an operator by a shell that was never started. A caller that
// wants a pipeline puts a program in the image that has one.
type Healthcheck struct {
	Test            []string `json:"test"`
	IntervalSeconds int      `json:"interval_seconds,omitempty"`
	TimeoutSeconds  int      `json:"timeout_seconds,omitempty"`
	Retries         int      `json:"retries,omitempty"`
}

// ServiceSettings is one compose service's runtime settings. Every field is
// optional: an empty one is a key the override does not write, which leaves
// whatever the application's own compose file says.
type ServiceSettings struct {
	Healthcheck *Healthcheck  `json:"healthcheck,omitempty"`
	Restart     RestartPolicy `json:"restart,omitempty"`
	// CPUs is a fraction of a core, compose's own `cpus`.
	CPUs float64 `json:"cpus,omitempty"`
	// Memory is a hard limit in bytes, compose's `mem_limit`.
	Memory uint64 `json:"memory,omitempty"`
	// Ports are "host:container" or "host:container/proto".
	Ports []string `json:"ports,omitempty"`
	// Volumes are "name-or-absolute-path:container-path" with an optional
	// ":ro".
	Volumes []string          `json:"volumes,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
	// Extra is the compose keys this schema does not model, written into the
	// service after everything above it. It is the escape hatch that keeps a
	// setting nobody anticipated from needing a migration, and it may not
	// name a key the schema already writes: two writers of one key is a
	// compose file whose meaning depends on which one ran last.
	Extra map[string]any `json:"extra,omitempty"`
}

// RuntimeSettings is an application's settings, per compose service. The
// service names are the ones in the application's own compose file; for an
// `image` application there is one, named after the application.
type RuntimeSettings struct {
	Services map[string]ServiceSettings `json:"services,omitempty"`
}

// Empty reports whether there is nothing to render, so no override file is
// written at all.
//
// A service named with nothing set counts as nothing: an override that said
// only "web:" would be a service mapped to null, which compose refuses
// outright, so the renderer skips such a service and this has to agree with
// it.
func (s RuntimeSettings) Empty() bool {
	for _, svc := range s.Services {
		if !svc.Empty() {
			return false
		}
	}
	return true
}

// Empty reports whether a service carries no setting at all.
func (s ServiceSettings) Empty() bool {
	return s.Healthcheck == nil && s.Restart == "" && s.CPUs == 0 && s.Memory == 0 &&
		len(s.Ports) == 0 && len(s.Volumes) == 0 && len(s.Labels) == 0 && len(s.Extra) == 0
}

// ServiceNames returns the services settings are set on, sorted, so every
// caller that walks them -- the renderer, the dashboard, a diff -- walks them
// in the same order.
func (s RuntimeSettings) ServiceNames() []string {
	names := make([]string, 0, len(s.Services))
	for name := range s.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ErrInvalidSettings is what every refusal below wraps, so an API handler
// answers 400 for the whole family with one errors.Is.
var ErrInvalidSettings = errors.New("invalid runtime settings")

// modelledKeys are the compose keys RuntimeSettings itself writes. Extra may
// not name one: the override would then carry the key twice, and which of
// them a host honoured would depend on the renderer's order rather than on
// anything a person decided.
var modelledKeys = map[string]bool{
	"healthcheck": true,
	"restart":     true,
	"cpus":        true,
	"mem_limit":   true,
	"ports":       true,
	"volumes":     true,
	"labels":      true,
}

// A compose service name, as compose itself spells one.
var serviceNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)

// ValidServiceName reports whether s can name a compose service. Reject
// before use; do not sanitise.
func ValidServiceName(s string) bool { return serviceNamePattern.MatchString(s) }

// A named volume, and a compose label key: both are what Docker accepts and
// neither may be mistaken for a path or a flag.
var (
	volumeNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	labelKeyPattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,254}$`)
	composeKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

// maxCPUs and maxRetries bound what a setting may say at all. Neither is a
// limit of Docker's: they are the point past which a value is certainly a
// mistake -- a typed core count off by three digits, a retry count that would
// keep a container unhealthy for a day.
const (
	maxCPUs    = 1024.0
	maxRetries = 100
)

// Validate reports the first thing wrong with the settings, or nil. It is
// what the API, MCP, the CLI and the store all call, so there is one answer
// to "is this storable" and the deploy that renders it never has to ask
// again.
func (s RuntimeSettings) Validate() error {
	for _, name := range s.ServiceNames() {
		if !ValidServiceName(name) {
			return fmt.Errorf("%w: %q is not a compose service name", ErrInvalidSettings, name)
		}
		if err := s.Services[name].validate(); err != nil {
			return fmt.Errorf("%w: service %q: %s", ErrInvalidSettings, name, err)
		}
	}
	return nil
}

// validate is one service's half of Validate, without the service's name in
// front of it: the caller adds that.
func (s ServiceSettings) validate() error {
	if !s.Restart.Valid() {
		return fmt.Errorf("%q is not a restart policy: use always, unless-stopped, on-failure or no", s.Restart)
	}
	if math.IsNaN(s.CPUs) || math.IsInf(s.CPUs, 0) || s.CPUs < 0 || s.CPUs > maxCPUs {
		return fmt.Errorf("cpus %v is not a core count between 0 and %g", s.CPUs, maxCPUs)
	}
	for _, port := range s.Ports {
		if err := ValidPortMapping(port); err != nil {
			return err
		}
	}
	for _, volume := range s.Volumes {
		if err := ValidVolumeMapping(volume); err != nil {
			return err
		}
	}
	for _, key := range sortedMapKeys(s.Labels) {
		if !labelKeyPattern.MatchString(key) {
			return fmt.Errorf("label %q is not a label name", key)
		}
		if strings.ContainsAny(s.Labels[key], "\n\r") {
			return fmt.Errorf("label %q has a newline in its value", key)
		}
	}
	for _, key := range sortedAnyKeys(s.Extra) {
		if !composeKeyPattern.MatchString(key) {
			return fmt.Errorf("extra key %q is not a compose key", key)
		}
		if modelledKeys[key] {
			return fmt.Errorf("extra key %q is a setting of its own: set it there, not in extra", key)
		}
	}
	if s.Healthcheck != nil {
		return s.Healthcheck.validate()
	}
	return nil
}

// healthcheckMarkers are compose's own words in the first position of a
// test. None of them is a program, so none of them belongs in an argv this
// package renders under CMD.
var healthcheckMarkers = map[string]bool{"CMD": true, "CMD-SHELL": true, "NONE": true}

// validate refuses a health check that could not run: an empty argv, a
// program that would be read as a flag, and compose's own markers, which say
// how to run a test rather than what to run.
func (h Healthcheck) validate() error {
	if len(h.Test) == 0 {
		return errors.New("healthcheck test is empty: give the program and its arguments, one element each")
	}
	if healthcheckMarkers[h.Test[0]] {
		return fmt.Errorf("healthcheck test starts with %q: give the program itself, not compose's marker "+
			"-- a test is argv and never a shell string", h.Test[0])
	}
	if err := ValidArgv(h.Test); err != nil {
		return fmt.Errorf("healthcheck test: %w", err)
	}
	if h.IntervalSeconds < 0 || h.TimeoutSeconds < 0 {
		return errors.New("healthcheck interval and timeout cannot be negative")
	}
	if h.Retries < 0 || h.Retries > maxRetries {
		return fmt.Errorf("healthcheck retries must be between 0 and %d", maxRetries)
	}
	return nil
}

// ValidArgv reports what is wrong with an argument vector, or nil. Every
// element travels to exec as a value of its own, so the only things refused
// here are the ones that could not be an argument at all: nothing to run, an
// empty program, a NUL or a newline, and a first element that a tool would
// read as a flag.
func ValidArgv(argv []string) error {
	if len(argv) == 0 {
		return errors.New("no command: give the program and its arguments, one element each")
	}
	if strings.TrimSpace(argv[0]) == "" {
		return errors.New("the first element is empty: it is the program to run")
	}
	if strings.HasPrefix(argv[0], "-") {
		return fmt.Errorf("%q would be read as a flag, not a program", argv[0])
	}
	for i, arg := range argv {
		if strings.ContainsAny(arg, "\x00\n\r") {
			return fmt.Errorf("argument %d contains a newline or a NUL", i)
		}
	}
	return nil
}

// ValidPortMapping reports what is wrong with "host:container" or
// "host:container/proto", or nil. Only the published form is accepted: a
// bare container port would have Docker choose the host port, and a setting
// whose effect nobody can predict is not a setting.
func ValidPortMapping(s string) error {
	spec, proto, hasProto := strings.Cut(s, "/")
	if hasProto && proto != "tcp" && proto != "udp" {
		return fmt.Errorf("port %q: protocol must be tcp or udp", s)
	}
	host, container, ok := strings.Cut(spec, ":")
	if !ok {
		return fmt.Errorf("port %q: use host:container, optionally with /tcp or /udp", s)
	}
	if err := validPortNumber(host); err != nil {
		return fmt.Errorf("port %q: host %s", s, err)
	}
	if err := validPortNumber(container); err != nil {
		return fmt.Errorf("port %q: container %s", s, err)
	}
	return nil
}

// validPortNumber is one side of a mapping: a decimal port in range.
func validPortNumber(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q is not a number between 1 and 65535", s)
	}
	return nil
}

// ValidVolumeMapping reports what is wrong with
// "name-or-absolute-path:container-path" with an optional ":ro" or ":rw", or
// nil. A relative source is refused rather than resolved: what it would be
// relative to is the checkout directory, which is machinator's own and not
// something an application should be able to reach into by accident.
func ValidVolumeMapping(s string) error {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return fmt.Errorf("volume %q: use source:/container/path, optionally with :ro", s)
	}
	source, target := parts[0], parts[1]
	if len(parts) == 3 && parts[2] != "ro" && parts[2] != "rw" {
		return fmt.Errorf("volume %q: the third field is ro or rw", s)
	}
	switch {
	case strings.HasPrefix(source, "/"):
		if strings.Contains(source, "..") {
			return fmt.Errorf("volume %q: the host path climbs out of itself", s)
		}
	case volumeNamePattern.MatchString(source):
		// A named volume; the renderer declares it at the top level so
		// compose does not refuse the file for naming a volume nothing
		// defines.
	default:
		return fmt.Errorf("volume %q: the source is an absolute path or a volume name", s)
	}
	if !strings.HasPrefix(target, "/") || strings.Contains(target, "..") {
		return fmt.Errorf("volume %q: the container path must be absolute", s)
	}
	return nil
}

// VolumeSource is the first field of a volume mapping and whether it is a
// named volume rather than a path on the host. The renderer needs both: a
// named volume has to be declared at the top level of the override, a bind
// mount does not.
func VolumeSource(mapping string) (source string, named bool) {
	source, _, _ = strings.Cut(mapping, ":")
	return source, !strings.HasPrefix(source, "/")
}

// sortedMapKeys and sortedAnyKeys give the two map shapes this file walks a
// fixed order, so a validation error and a rendered file are the same for the
// same input.
func sortedMapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedAnyKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
