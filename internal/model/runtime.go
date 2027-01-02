package model

// An application's runtime settings are the knobs an earlier release put on
// the compose file of a deploy. They are stored per application and still
// part of it.

// RestartPolicy is Docker's own restart vocabulary, and nothing wider.
type RestartPolicy string

const (
	RestartOnFailure RestartPolicy = "on-failure"
	RestartNo        RestartPolicy = "no"
)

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
