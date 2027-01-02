package model

// The specs below are what a hub of an earlier release sent an agent with a command of a kind no hub sends any more.
// They stay because [Command] decodes them.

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
	// the one credential in machinator that may sit in a URL.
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
	// repository the agent tags with the commit it checked out. Empty for
	// every command but that one.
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
	// with; the agent's default when unset.
	Builder string `json:"builder,omitempty"`
}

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
