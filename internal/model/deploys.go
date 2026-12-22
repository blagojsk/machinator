package model

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// A deploy is one application brought up on one host: the hub records a
// Deployment per host, sends the host a Command carrying a DeploySpec, and
// writes back what came home -- the commit, the image set, the build log and
// the outcome. Rolling back is the same shape with the image set of an
// earlier deployment pinned over the compose file.

// DeploymentKind is what a deployment did: brought the application up from
// its source, or put an earlier image set back.
type DeploymentKind string

const (
	DeployKind   DeploymentKind = "deploy"
	RollbackKind DeploymentKind = "rollback"
)

// Valid reports whether k is one of the two deployment kinds.
func (k DeploymentKind) Valid() bool {
	return k == DeployKind || k == RollbackKind
}

// DeploymentStatus is where a deployment has got to. It only ever moves
// forward: queued until the hub hands it to a host, running while the host
// has it, and then one of the two ends.
type DeploymentStatus string

const (
	DeploymentQueued    DeploymentStatus = "queued"
	DeploymentRunning   DeploymentStatus = "running"
	DeploymentSucceeded DeploymentStatus = "succeeded"
	DeploymentFailed    DeploymentStatus = "failed"
)

// Valid reports whether s is one of the four statuses.
func (s DeploymentStatus) Valid() bool {
	switch s {
	case DeploymentQueued, DeploymentRunning, DeploymentSucceeded, DeploymentFailed:
		return true
	}
	return false
}

// Done reports whether a deployment has finished, either way.
func (s DeploymentStatus) Done() bool {
	return s == DeploymentSucceeded || s == DeploymentFailed
}

// Deployment is one application deployed to one host, once. A deploy over
// three hosts is three of these sharing a Number: the number is the act, and
// the host is which part of it this row is.
type Deployment struct {
	ID            string `json:"id"` // eight hex characters
	OrgID         string `json:"org_id"`
	ApplicationID string `json:"application_id"`
	HostID        string `json:"host_id"`
	// Number counts deploys of one application, ascending from 1. Every row
	// of one deploy carries the same one.
	Number int            `json:"number"`
	Kind   DeploymentKind `json:"kind"`
	// RollbackOf is the deployment a rollback is going back to, and "" for a
	// deploy.
	RollbackOf string `json:"rollback_of"`
	// Commit is what the host checked out, filled in from the result.
	Commit string `json:"commit"`
	// Ref is what this deployment was asked for, overriding the
	// application's own source ref: a branch, a tag or a commit. Empty is
	// the application's own, which is every ordinary deploy.
	Ref string `json:"ref"`
	// ImageSet is service name to the image reference, with digest, that the
	// host actually brought up. It is what a rollback to this deployment
	// pins.
	ImageSet map[string]string `json:"image_set"`
	// Log is the combined output of every step the host ran, in order. A
	// listing leaves it empty; reading one deployment fills it in.
	Log        string           `json:"log"`
	Status     DeploymentStatus `json:"status"`
	Actor      string           `json:"actor"` // the token, the user, "hook" or "cli"
	StartedAt  time.Time        `json:"started_at"`
	FinishedAt time.Time        `json:"finished_at"`
	// StreamID is where this deployment's build log is arriving live, and is
	// set only while it is running and only on a hub that is the one running
	// it: it is held in that process's memory and never in a column, so a
	// deployment read after it finished carries none and Log is the whole of
	// what it printed.
	StreamID string `json:"stream_id,omitempty"`
}

// DeploySpec is what a deploy command carries to a host: everything the
// agent needs to bring the application up without asking the hub anything
// else.
//
// Variables travel in clear. They have to: they become the application's
// .env on the host, and nothing on the host can open a ciphertext the hub
// sealed. The channel is the agent's own authenticated long-poll to the hub,
// over the TLS the reverse proxy terminates.
type DeploySpec struct {
	ApplicationID   string            `json:"application_id"`
	ApplicationName string            `json:"application_name"`
	Project         string            `json:"project"`
	Environment     string            `json:"environment"`
	Kind            ApplicationKind   `json:"kind"`
	Source          DeploySource      `json:"source"`
	Variables       map[string]string `json:"variables"`
	// Compose is a compose file the hub wrote, deployed as it stands with
	// nothing cloned and nothing generated on the host. It is how a managed
	// database runs -- see "Databases and backups" -- and it is empty for
	// every application, whose compose file comes from its own source.
	Compose string `json:"compose,omitempty"`
	// Settings are the application's runtime settings, which the agent
	// renders into a compose override beside the compose file. An added key,
	// never a changed one: an agent that predates it simply deploys without
	// the override, as it always did.
	Settings RuntimeSettings `json:"settings,omitempty"`
	// ImageSet and Commit are the rollback's own: what to pin each service
	// to, and which commit's compose file to pin it over. Both are empty for
	// a deploy.
	ImageSet map[string]string `json:"image_set,omitempty"`
	Commit   string            `json:"commit,omitempty"`
	// Ref overrides the application's own source ref for this one deploy: a
	// branch, a tag or a commit the caller named. Empty is the
	// application's.
	Ref string `json:"ref,omitempty"`
	// BaseDir is the directory inside the repository the application lives
	// in; the compose path is relative to it. Empty is the repository root.
	BaseDir string `json:"base_dir,omitempty"`
	// CloneURL, when set, is what this deploy clones instead of Source.URL:
	// a GitHub App's short-lived installation token in its userinfo. It is
	// the one credential in machinator that may sit in a URL, which is why
	// internal/deploy keeps it out of the build log and sets the checkout's
	// remote back to Source.URL as soon as the clone is done.
	CloneURL string `json:"clone_url,omitempty"`
	// DeployKey is the OpenSSH private key an application on a deploy-key
	// source clones with. Like Variables it travels in clear over the
	// agent's own authenticated long-poll, and lands in a 0600 file.
	DeployKey string `json:"deploy_key,omitempty"`
	// BuildArgs are the resolved variables marked build_time: what a build
	// needs before there is a container with an .env to read. Every one of
	// them is in Variables too, so an agent that predates this key still
	// writes exactly the .env it always did.
	BuildArgs map[string]string `json:"build_args,omitempty"`
	// Registry is the credential this deploy logs in to a registry with,
	// before it pulls a private image and before a build host pushes one. It
	// travels in clear over the same channel and for the same reason
	// Variables and DeployKey do: `docker login` needs the password itself
	// and nothing on a host can open a ciphertext the hub sealed. The agent
	// puts it on the command's stdin, never in an argument.
	Registry *RegistryCredential `json:"registry,omitempty"`
	// ImageRepository is where a build_application pushes what it built: the
	// repository [BuildImageRepository] names, which the agent tags with the
	// commit it checked out. Empty for every command but that one.
	ImageRepository string `json:"image_repository,omitempty"`
}

// DeploySource is the application's source as a deploy reads it, flattened
// out of the application's own [Source] object so the agent parses a struct
// rather than a map.
type DeploySource struct {
	URL   string `json:"url"`   // the git repository, for every kind but image
	Ref   string `json:"ref"`   // the branch or tag to check out; "main" when unset
	Path  string `json:"path"`  // the compose file inside the repository; "compose.yml" when unset
	Image string `json:"image"` // the image to run, for the image kind
	// Dockerfile is the Dockerfile a dockerfile application builds, relative
	// to the base directory; "Dockerfile" when unset.
	Dockerfile string `json:"dockerfile,omitempty"`
	// Context is the build context, relative to the base directory; the base
	// directory itself when unset.
	Context string `json:"context,omitempty"`
	// BuildDir is the directory a static application serves, relative to the
	// base directory; the base directory itself when unset.
	BuildDir string `json:"build_dir,omitempty"`
	// Builder is the buildpack builder image a buildpack application is built
	// with; DefaultBuilder when unset.
	Builder string `json:"builder,omitempty"`
}

// The defaults a source leaves out. A repository whose compose file is where
// everyone puts it, on the branch everyone uses, needs neither field set, and
// a Dockerfile at the root of a build context needs none of the four below.
const (
	DefaultRef         = "main"
	DefaultComposePath = "compose.yml"
	DefaultDockerfile  = "Dockerfile"
	// DefaultBuilder is the builder a buildpack application is built with
	// when it names none: the general-purpose one the buildpacks project
	// publishes, which detects the common language runtimes.
	DefaultBuilder = "paketobuildpacks/builder-jammy-base"
)

// DeploySourceOf reads the four deploy keys out of an application's source
// object. A key the object does not carry comes back empty, and the two with
// defaults are filled in here so the agent never has to.
//
// Image falls back to ref: `app add --kind image --source-ref nginx:1.27`
// writes the image reference under ref, and an image reference is never a
// git ref, so reading one as the other is unambiguous. There is no such
// fallback for url: a repository and a git ref are both plausible values of
// ref, and guessing between them is how a deploy checks out the wrong thing.
func DeploySourceOf(s Source) DeploySource {
	out := DeploySource{
		URL:        sourceString(s, "url"),
		Path:       sourceString(s, "path"),
		Image:      sourceString(s, "image"),
		Dockerfile: sourceString(s, "dockerfile"),
		Context:    sourceString(s, "context"),
		BuildDir:   sourceString(s, "build_dir"),
		Builder:    sourceString(s, "builder"),
	}
	if out.URL != "" {
		out.Ref = sourceString(s, "ref")
	} else if out.Image == "" {
		out.Image = sourceString(s, "ref")
	}
	if out.Ref == "" {
		out.Ref = DefaultRef
	}
	if out.Path == "" {
		out.Path = DefaultComposePath
	}
	if out.Dockerfile == "" {
		out.Dockerfile = DefaultDockerfile
	}
	if out.Builder == "" {
		out.Builder = DefaultBuilder
	}
	return out
}

// sourceString reads one string key out of a source object, treating a key
// of another type as absent: the column is any JSON object, so a caller can
// have put a number where a string belongs.
func sourceString(s Source, key string) string {
	v, ok := s[key]
	if !ok {
		return ""
	}
	str, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(str)
}

// A git ref is a branch or a tag, and it reaches `git clone --branch` and
// `git checkout` as an argument of its own. Nothing here can be mistaken for
// a flag or for a path escaping the checkout.
var refPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// ValidRef reports whether s is safe to hand to git as a ref. Reject before
// use; do not sanitise.
func ValidRef(s string) bool {
	if !refPattern.MatchString(s) {
		return false
	}
	// A leading "-" would be read as a flag, and ".." as a way out of the
	// checkout; the character class alone allows both.
	return !strings.HasPrefix(s, "-") && !strings.Contains(s, "..")
}

// A path inside a checkout: the compose file, the base directory a monorepo's
// application lives in, and every watch path a webhook matches against. It is
// relative, cannot climb out, and cannot be read as a flag.
var repositoryPathPattern = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]{0,255}$`)

// ValidRepositoryPath reports whether s is a path inside a checkout, in the
// one canonical spelling a push webhook's own paths already come in: no
// leading "./", no doubled "/", no trailing "/", no "." segment. A base
// directory or a watch path that only looks equivalent -- "./services/api"
// for "services/api" -- would otherwise never match the paths GitHub's push
// payload names, silently turning every push into one this hub does not
// deploy. Reject before use; do not sanitise.
func ValidRepositoryPath(s string) bool {
	if !repositoryPathPattern.MatchString(s) || strings.Contains(s, "..") {
		return false
	}
	for _, segment := range strings.Split(s, "/") {
		if segment == "" || segment == "." {
			return false
		}
	}
	return true
}

// An image reference is what an image application runs, what a build tags,
// and what a buildpack builder is named by. It reaches docker as an argument
// of its own, so nothing that a shell, a flag parser or a compose file would
// read as something else is admitted.
var imageReferencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,255}$`)

// ValidImageReference reports whether s is an image reference. Reject before
// use; do not sanitise.
func ValidImageReference(s string) bool {
	return imageReferencePattern.MatchString(s) && !strings.Contains(s, "..")
}

// A commit is what `git rev-parse HEAD` printed and what a rollback checks
// out again.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// ValidCommit reports whether s is a git object name.
func ValidCommit(s string) bool { return commitPattern.MatchString(s) }

// The four repository forms a deploy will clone. https and ssh are how a
// hosted repository is reached; git@host:path is the scp-like form every git
// host prints; file:// is a repository on the host itself -- a mirror, or a
// bare repository an operator keeps beside the agent.
var (
	scpLikePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:[A-Za-z0-9._/~-]+$`)
	urlSchemes     = []string{"https://", "ssh://", "file://"}
)

// ValidRepositoryURL reports whether s is one of the forms a deploy clones.
// Anything else -- git://, http://, a bare path, a string starting with a
// dash -- is refused rather than passed to git and hoped about.
//
// A url that hides a credential in its userinfo is refused too, however well
// formed. git writes the url it was given into the checkout's .git/config and
// the deploy writes it into the build log, so `https://user:token@host/repo`
// would put a secret in clear in two places the hub serves to whoever can
// read a deployment.
//
// What counts as a credential depends on the scheme. Over https anything
// before the "@" does -- a forge takes a token as the username with no
// password at all -- so no userinfo is allowed. Over ssh the credential is a
// key on the host and the username is just a name, so `ssh://git@host/path`
// is ordinary and allowed; only a password after a ":" is refused.
//
// A private repository the host has no key for is reached through a git
// source instead -- see [GitSource]. The credential the hub holds never
// reaches this url: a deploy key travels beside it and a GitHub App's token
// travels in [DeploySpec.CloneURL], which [ValidCloneURL] governs and which
// the checkout's remote is set back off as soon as the clone is done.
func ValidRepositoryURL(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\n\r") {
		return false
	}
	for _, scheme := range urlSchemes {
		if !strings.HasPrefix(s, scheme) || len(s) == len(scheme) {
			continue
		}
		userinfo, ok := userinfoOf(s[len(scheme):])
		if !ok {
			return true
		}
		return scheme == "ssh://" && !strings.Contains(userinfo, ":")
	}
	return scpLikePattern.MatchString(s)
}

// cloneURLPattern is what a hub-minted clone url may look like: https, a
// userinfo of the token forms a forge issues, and an ordinary host and path.
// It is deliberately narrow -- this is the one url in machinator allowed to
// carry a credential, and the only thing that builds one is the hub itself.
var cloneURLPattern = regexp.MustCompile(`^https://[A-Za-z0-9._~%+-]+:[A-Za-z0-9._~%+-]+@[A-Za-z0-9.-]+(:\d+)?/[A-Za-z0-9._/~-]+$`)

// ValidCloneURL reports whether s is a clone url the hub minted for one
// deploy: https with a credential in its userinfo, which
// [ValidRepositoryURL] refuses for exactly the reasons this one is bounded
// to. It is never a caller's string -- an application's url still goes
// through ValidRepositoryURL -- so what this admits is only what
// [GitHubCloneURL] builds.
func ValidCloneURL(s string) bool {
	return cloneURLPattern.MatchString(s)
}

// userinfoOf returns what a url puts before the "@" of its authority, and
// whether there was any. The scp-like form has its own pattern and never
// reaches here: its "@" is the separator, not userinfo.
func userinfoOf(rest string) (string, bool) {
	authority, _, _ := strings.Cut(rest, "/")
	userinfo, _, ok := strings.Cut(authority, "@")
	return userinfo, ok
}

// PreviousSucceededDeployment is what "roll back" means with no deployment
// named: the newest succeeded deployment of the set before the one running.
// history is an application's deployments newest first, as the store lists
// them, and every host of one deploy shares a Number -- so the first
// succeeded number is what is running and the next one down is what to put
// back.
//
// It lives here because two callers apply the rule and neither can see the
// other: the hub's Service, and the management CLI, which writes to the
// database with no Service to go through.
func PreviousSucceededDeployment(history []Deployment) (Deployment, bool) {
	current := 0
	for _, d := range history {
		if d.Status != DeploymentSucceeded {
			continue
		}
		if current == 0 {
			current = d.Number
			continue
		}
		if d.Number != current {
			return d, true
		}
	}
	return Deployment{}, false
}

// A compose project name is docker compose's own key for everything it
// brings up, so it has to satisfy docker compose's own rule. It is built
// from the project, environment and application names, which is why those
// names have to be usable rather than made usable.
var composeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// An application id is what makes a compose project name unique and what
// names the directory a checkout lives in. Eight hex characters, and nothing
// that could be a path segment or a compose name of its own.
var applicationIDPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

// ValidApplicationID reports whether s is an application id.
func ValidApplicationID(s string) bool { return applicationIDPattern.MatchString(s) }

// ComposeProject is the name docker compose keys everything an application
// brings up by: the project, the environment and the application for a
// person to read, and the application id so that no two applications can
// ever key the same one. It is stable across deploys, which is what makes
// the second one an update rather than a second copy.
//
// The id is not decoration. "-" is both the separator here and a character a
// name may contain, so the three names alone are ambiguous: project "a-b" in
// environment "c" and project "a" in environment "b-c" join to the same
// string. Two applications sharing a compose project share its containers,
// and the next `up --remove-orphans` would take the other one's away.
//
// Renaming a project, an environment or an application therefore changes the
// key and leaves the old stack running under the old one, to be brought down
// by hand. That is visible and recoverable; deleting a neighbour's
// containers is neither.
//
// It lives here rather than in the agent's executor because every side needs
// it: the agent to bring the stack up, the hub to name the network the proxy
// joins to reach it, and the hub again to refuse a managed database whose
// names would not make a usable one rather than letting the deploy fail on
// the host.
func ComposeProject(project, environment, application, applicationID string) (string, error) {
	if !ValidApplicationID(applicationID) {
		return "", fmt.Errorf("application id %q is not an id", applicationID)
	}
	name := strings.Join([]string{project, environment, application, applicationID}, "-")
	if !composeNamePattern.MatchString(name) {
		return "", Refused(fmt.Errorf("compose project name %q is not usable: the project, environment and application "+
			"names must be lower-case letters, digits, - and _, and the four together must fit in 63 characters", name))
	}
	return name, nil
}

// ValidComposeName reports whether s is usable as a compose project or
// service name. The proxy's own validation reads it: a route names a service
// on a project's network, and neither reaches Docker unless it could have
// been written by a deploy.
func ValidComposeName(s string) bool { return composeNamePattern.MatchString(s) }

// TaskSpec is what a run_application_task command carries to a host:
// everything the agent needs to reach the application's compose project and
// the argv to run inside one of its services.
//
// The argv is here because the hub read it out of the task's row, not
// because a request supplied it. Target on the command is the task's id, and
// an agent that received a spec whose argv does not validate refuses it
// before anything runs.
type TaskSpec struct {
	TaskID          string          `json:"task_id"`
	Name            string          `json:"name"`
	ApplicationID   string          `json:"application_id"`
	ApplicationName string          `json:"application_name"`
	Project         string          `json:"project"`
	Environment     string          `json:"environment"`
	Kind            ApplicationKind `json:"kind"`
	Source          DeploySource    `json:"source"`
	// Service is the compose service to run inside; empty means the
	// application's own name, which is the one service an image application
	// has.
	Service string   `json:"service"`
	Argv    []string `json:"argv"`
}
