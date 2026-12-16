package model

import (
	"strings"
	"time"
)

// A git source is a credential the hub holds so that a private repository can
// be cloned without a key having been put on every host first: a deploy key
// the hub generated, or a GitHub App installation it can mint tokens for.
//
// The record below is what every reader sees. The private half never leaves
// the store except into a deploy's own command -- see [DeploySpec] -- so
// nothing here carries it.

// GitSourceKind names how a git source authenticates.
type GitSourceKind string

const (
	// GitHubAppSource is a GitHub App installation: the hub holds the app's
	// private key and mints a short-lived installation token per deploy.
	GitHubAppSource GitSourceKind = "github_app"
	// DeployKeySource is an ed25519 keypair the hub generated. Its public
	// half is added to the repository as a deploy key, on any forge that
	// takes one, and the private half travels to the host with the deploy.
	DeployKeySource GitSourceKind = "deploy_key"
)

// GitSourceKinds is every kind, in the order a picker offers them.
var GitSourceKinds = []GitSourceKind{DeployKeySource, GitHubAppSource}

// Valid reports whether k is one of the known kinds.
func (k GitSourceKind) Valid() bool {
	for _, known := range GitSourceKinds {
		if k == known {
			return true
		}
	}
	return false
}

// GitSource is one credential the hub holds, as every reader sees it. There
// is no field for the private material on purpose: an API response, an MCP
// result and a page all encode this type, and a key that is not on it cannot
// be leaked by one of them forgetting to redact.
type GitSource struct {
	ID    string        `json:"id"` // eight hex characters
	OrgID string        `json:"org_id"`
	Kind  GitSourceKind `json:"kind"`
	Name  string        `json:"name"` // unique inside the organization
	// PublicKey is the deploy key's public half, the one line that is added
	// to a repository's deploy keys. It is empty for a GitHub App, which
	// authenticates with a token rather than a key.
	PublicKey string    `json:"public_key"`
	CreatedAt time.Time `json:"created_at"`
}

// GitSourceConfig is the sealed half of a git source: everything the hub needs
// to authenticate and nothing anything above the store may read back. It is
// stored as one AES-256-GCM ciphertext under the organization's own derived
// key, exactly as a variable's value is.
//
// One struct for both kinds rather than two: the column holds one ciphertext,
// and a kind reads the fields that belong to it. A field a kind does not use
// is empty.
type GitSourceConfig struct {
	// PrivateKey is a deploy key's private half, in OpenSSH's own format --
	// what `ssh -i` reads.
	PrivateKey string `json:"private_key,omitempty"`
	// AppID, InstallationID, AppPrivateKey and WebhookSecret are a GitHub
	// App's: the app the JWT is issued for, the installation a token is
	// minted against, the RSA key the JWT is signed with, and the secret its
	// push webhooks are signed with.
	AppID          string `json:"app_id,omitempty"`
	InstallationID string `json:"installation_id,omitempty"`
	AppPrivateKey  string `json:"app_private_key,omitempty"`
	WebhookSecret  string `json:"webhook_secret,omitempty"`
}

// ValidGitHubID reports whether s is one of GitHub's own numeric ids -- an app
// id or an installation id. They reach a URL path and a JWT claim, so they are
// digits and nothing else.
func ValidGitHubID(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// A repository path inside a forge: "owner/repo", which is what a push
// webhook calls full_name and what an application's https url ends in.
const gitHubHost = "github.com"

// GitHubRepository reads the "owner/repo" out of a repository url, and
// reports whether there was one on github.com. It is how a push webhook
// finds the applications it applies to: the payload names the repository by
// full name and an application names it by url, so one of them has to be
// reduced to the other and the url is the one that carries the noise.
//
// The host is checked and not only stripped: an application whose url points
// at another forge -- a typo, or a repository moved without its source
// updated -- must not silently match a GitHub push by an "owner/repo" that
// happens to coincide, and a GitHub App source must not mint a token into a
// clone url built from a host it was never installed on.
//
// Every form ValidRepositoryURL accepts is read: https://github.com/o/r.git,
// ssh://git@github.com/o/r, git@github.com:o/r.git.
func GitHubRepository(url string) (string, bool) {
	rest := url
	for _, scheme := range []string{"https://", "ssh://"} {
		if trimmed, ok := strings.CutPrefix(rest, scheme); ok {
			rest = trimmed
			// Userinfo is part of the authority and never part of the path.
			if _, after, found := strings.Cut(rest, "@"); found {
				rest = after
			}
			host, path, found := strings.Cut(rest, "/")
			if !found || !validGitHubHost(host) {
				return "", false
			}
			return normalizeRepository(path)
		}
	}
	// The scp-like form: [user@]host:path, host and path split on the first
	// colon.
	authority, path, found := strings.Cut(rest, ":")
	if !found {
		return "", false
	}
	host := authority
	if _, after, hasUser := strings.Cut(authority, "@"); hasUser {
		host = after
	}
	if !validGitHubHost(host) {
		return "", false
	}
	return normalizeRepository(path)
}

// validGitHubHost reports whether host -- an authority's host, a trailing
// port cut off if it carries one -- names github.com. The comparison is
// case-insensitive, as DNS names are.
func validGitHubHost(host string) bool {
	host, _, _ = strings.Cut(host, ":")
	return strings.EqualFold(host, gitHubHost)
}

// normalizeRepository turns a repository path into the "owner/repo" a forge
// calls its full name: no leading slash, no ".git" suffix, and nothing below
// the second segment.
func normalizeRepository(path string) (string, bool) {
	path = strings.TrimPrefix(path, "/")
	path = strings.TrimSuffix(path, "/")
	path = strings.TrimSuffix(path, ".git")
	owner, repo, ok := strings.Cut(path, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", false
	}
	return owner + "/" + repo, true
}

// GitHubCloneURL is the url the hub sends a deploy of a GitHub repository: the token as the password of the
// userinfo, which is the one place in machinator a credential may sit in a URL. The agent takes the token out
// before it runs git, so it is on no command line and in no checkout's configuration -- see internal/deploy.
func GitHubCloneURL(repository, token string) string {
	return "https://x-access-token:" + token + "@" + gitHubHost + "/" + repository + ".git"
}
