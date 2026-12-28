package model

import (
	"strings"
	"time"
)

// The hierarchy inside an organization: a project holds environments, an
// environment holds applications, and an application names the hosts it runs
// on. A host record gains nothing from any of it -- an application points at
// its hosts, never the other way round, so a host is still only what an agent
// reports about a machine.

// Project is a grouping of applications inside one organization. Its name is
// unique per organization, and a project is what a team is granted access to
// once teams exist.
type Project struct {
	ID          string    `json:"id"` // eight hex characters, assigned when it is created
	OrgID       string    `json:"org_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
}

// Environment is one deployment target inside a project -- production or
// staging, or whatever else a project adds. Its name is unique per project.
type Environment struct {
	ID        string    `json:"id"`
	OrgID     string    `json:"org_id"`
	ProjectID string    `json:"project_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// DefaultEnvironments are created with every new project, in this order. They
// are ordinary environments afterwards: either can be removed, and a project
// can add more.
var DefaultEnvironments = []string{"production", "staging"}

// ApplicationKind names how an application is defined. The vocabulary is
// deliberately small: a new kind is a new constant here, the check in the
// migration that follows it, and whatever runs it.
type ApplicationKind string

const (
	KindCompose    ApplicationKind = "compose"    // a compose file
	KindImage      ApplicationKind = "image"      // a prebuilt image from a registry
	KindStatic     ApplicationKind = "static"     // static files behind a web server
	KindDockerfile ApplicationKind = "dockerfile" // a Dockerfile in the repository
	KindBuildpack  ApplicationKind = "buildpack"  // source with no Dockerfile, built by a buildpack
)

// ApplicationKinds is every kind, in the order a picker offers them.
var ApplicationKinds = []ApplicationKind{KindCompose, KindImage, KindStatic, KindDockerfile, KindBuildpack}

// BuiltKinds are the kinds whose image a deploy produces rather than pulls: a
// Dockerfile in the repository, a static site's generated one, or a
// buildpack's. All three share one path -- clone, build, then bring up the
// same generated one-service compose file [KindImage] uses, naming the image
// that was just built -- so runtime settings, the proxy's routes and rollback
// by digest keep working unchanged.
var BuiltKinds = []ApplicationKind{KindStatic, KindDockerfile, KindBuildpack}

// Built reports whether k is a kind a deploy builds an image for.
func (k ApplicationKind) Built() bool {
	for _, known := range BuiltKinds {
		if k == known {
			return true
		}
	}
	return false
}

// Clones reports whether k reaches a git repository. Every kind but image
// does, which is what decides whether a git source's credential is worth
// resolving for one deploy.
func (k ApplicationKind) Clones() bool {
	return k == KindCompose || k.Built()
}

// Valid reports whether k is one of the known kinds.
func (k ApplicationKind) Valid() bool {
	for _, known := range ApplicationKinds {
		if k == known {
			return true
		}
	}
	return false
}

// Source is where an application's definition comes from. It is a JSON object
// and nothing more here: today it carries {"kind": ..., "ref": ...}, and
// deploys will put a commit, a base directory and a registry credential in it
// without this type or the column under it changing shape.
//
// A map rather than a struct on purpose -- a key this build does not know is
// carried through a read and a write instead of being dropped.
type Source map[string]any

// SourceOf builds the object the CLI and the API assemble from a kind and a
// reference. It is the one shape everything writes today.
func SourceOf(kind ApplicationKind, ref string) Source {
	return Source{"kind": string(kind), "ref": ref}
}

// ApplicationHealth is what an application's containers and bound checks say about it together, derived and never
// stored.
type ApplicationHealth string

const (
	// ApplicationHealthy means every known container is running and none is unhealthy, and no bound check is down.
	ApplicationHealthy ApplicationHealth = "healthy"
	// ApplicationDegraded means something is wrong and something still works.
	ApplicationDegraded ApplicationHealth = "degraded"
	// ApplicationDown means nothing the application is made of is running or passing.
	ApplicationDown ApplicationHealth = "down"
	// ApplicationUnknown means there is nothing to judge it by, or every host it runs on is offline.
	ApplicationUnknown ApplicationHealth = "unknown"
)

// Application is one deployable thing in one environment, on zero or more of
// the organization's hosts. Its name is unique per environment.
type Application struct {
	ID            string          `json:"id"`
	OrgID         string          `json:"org_id"`
	ProjectID     string          `json:"project_id"`
	EnvironmentID string          `json:"environment_id"`
	Name          string          `json:"name"`
	Kind          ApplicationKind `json:"kind"`
	Source        Source          `json:"source"`
	// Hosts are host ids, never names: a name is what a person types and a
	// host can be renamed, an id is what the row means. Service resolves
	// either into these before a write.
	Hosts []string `json:"hosts"`
	// SourceID is the git source the repository is cloned with -- a deploy
	// key or a GitHub App the hub holds. Empty means the url is reached with
	// whatever the host itself has, which covers every public repository and
	// every one whose key is already on the box.
	SourceID string `json:"source_id"`
	// Health is derived by Service on every read and never stored; a value a caller sends is ignored.
	Health ApplicationHealth `json:"health"`
	// BaseDir is the directory inside the repository this application lives
	// in, and the compose path is relative to it. Empty is the repository's
	// own root.
	BaseDir string `json:"base_dir"`
	// WatchPaths are the repository paths a push has to touch for a webhook
	// to deploy this application. Empty watches BaseDir, which for an
	// application at the root is the whole repository.
	WatchPaths []string `json:"watch_paths"`
	// RegistryID names the registry credential this application's images are
	// reached with: the private registry a kind image pulls from, and the one
	// a build host pushes to. Empty is a public image and a build that never
	// leaves the host it ran on.
	RegistryID string `json:"registry_id"`
	// BuildHostID is the host that builds this application's image instead of
	// the hosts that run it. It is a host id and **not** a foreign key, for
	// the same reason Hosts is not: removing a host must not be refused
	// because an application still names it, and a deploy that cannot reach
	// the builder says so in its own log. Empty builds on each target host.
	BuildHostID string `json:"build_host_id"`
	// Settings are the runtime knobs a deploy renders into a compose
	// override beside the compose file. They are their own column and their
	// own write: UpdateApplication never touches them, so replacing an
	// application wholesale cannot quietly erase what its containers were
	// limited to.
	Settings RuntimeSettings `json:"settings"`
	// PreviewOf is the id of the application this one is a preview of, and "" for an application that is not one.
	PreviewOf string    `json:"preview_of"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// WatchedPrefixes is what a push has to have touched for this application to
// deploy: its base directory and every watch path. An empty result means the
// whole repository -- an application at the root with no watch paths deploys
// on any push, which is what an application that is a repository of its own
// wants and what every application meant before monorepo paths existed.
func (a Application) WatchedPrefixes() []string {
	prefixes := make([]string, 0, len(a.WatchPaths)+1)
	if a.BaseDir != "" {
		prefixes = append(prefixes, a.BaseDir)
	}
	for _, p := range a.WatchPaths {
		if p != "" {
			prefixes = append(prefixes, p)
		}
	}
	return prefixes
}

// Touches reports whether any of the files a push changed lies under one of
// this application's watched prefixes. An application watching the whole
// repository is touched by anything, and so is one asked about no files at
// all: a push whose changed files are not known has to be assumed to matter.
func (a Application) Touches(files []string) bool {
	prefixes := a.WatchedPrefixes()
	if len(prefixes) == 0 || len(files) == 0 {
		return true
	}
	for _, file := range files {
		for _, prefix := range prefixes {
			if underPrefix(file, prefix) {
				return true
			}
		}
	}
	return false
}

// underPrefix reports whether file is prefix itself or lies inside it. The
// separator is what makes it a directory: "services/apid/main.go" is not
// under "services/api", and comparing the strings alone would say it is.
func underPrefix(file, prefix string) bool {
	prefix = strings.Trim(prefix, "/")
	file = strings.TrimPrefix(file, "/")
	if prefix == "" {
		return true
	}
	return file == prefix || strings.HasPrefix(file, prefix+"/")
}

// SourceSystemd is the Source of a discovered application that is a systemd service.
const SourceSystemd = "systemd"

// DiscoveredApplication is one application on a host that machinator did not
// deploy: containers an existing deployment tool has already grouped, found
// from whatever labels that tool leaves on them, or a systemd service the
// operator named as an application -- see the discovered-applications spec.
// Source names how it was found: "compose" for Docker Compose's own project
// label, the custom label key an operator configured otherwise, or
// [SourceSystemd].
type DiscoveredApplication struct {
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Source      string `json:"source"`
	// State is the stack's state when Source is "compose", and empty otherwise.
	State      StackState        `json:"state,omitempty"`
	Health     ApplicationHealth `json:"health"`
	Containers []Container       `json:"containers"`
	// Unit is the service when Source is [SourceSystemd], and nil otherwise.
	Unit *Unit `json:"unit,omitempty"`
}

// StackOwner says which of machinator's own records a compose stack is.
type StackOwner string

const (
	// StackOwnerApplication is a project whose name ends with an application id deployed on the host.
	StackOwnerApplication StackOwner = "application"
	// StackOwnerDatabase is a project whose name ends with a managed database id.
	StackOwnerDatabase StackOwner = "database"
	// StackOwnerDiscovered is a project that is neither: some other tool or a person brought it up.
	StackOwnerDiscovered StackOwner = "discovered"
)

// StackState is derived from a stack's containers and nothing else.
type StackState string

const (
	// StackRunning is a stack whose containers are all running.
	StackRunning StackState = "running"
	// StackPartial is a stack some of whose containers are running and some are not.
	StackPartial StackState = "partial"
	// StackStopped is a stack none of whose containers is running.
	StackStopped StackState = "stopped"
)

// Stack is the set of containers on one host carrying the same com.docker.compose.project label, grouped in the hub
// from the container snapshot -- see the compose-stacks spec.
type Stack struct {
	HostID      string            `json:"host_id"`
	Project     string            `json:"project"`
	Environment string            `json:"environment"`
	Owner       StackOwner        `json:"owner"`
	State       StackState        `json:"state"`
	Health      ApplicationHealth `json:"health"`
	Services    []string          `json:"services"`
	Containers  []Container       `json:"containers"`
}

// TagKind names what a tag is attached to. A tag is the cross-cutting view --
// "everything with tag=payments", whatever level it lives at -- so one table
// serves all four and the kind says which.
type TagKind string

const (
	TagProject     TagKind = "project"
	TagEnvironment TagKind = "environment"
	TagApplication TagKind = "application"
	TagHost        TagKind = "host"
)

// TagKinds is every kind a tag may be attached to.
var TagKinds = []TagKind{TagProject, TagEnvironment, TagApplication, TagHost}

// Valid reports whether k is one of the four tag kinds.
func (k TagKind) Valid() bool {
	for _, known := range TagKinds {
		if k == known {
			return true
		}
	}
	return false
}

// Tag is one label on one target. There is no row for a target with no tags:
// a tag exists or it does not.
type Tag struct {
	Kind     TagKind `json:"kind"`
	TargetID string  `json:"target_id"`
	Tag      string  `json:"tag"`
}
