package model

import (
	"regexp"
	"strings"
	"time"
)

// A registry is an image registry the hub holds a credential for: a server, a
// username, and a password sealed at rest. It is what lets kind image name a
// private image, and what a build host pushes to so an image built on one
// machine can be run on another.

// Registry is one registry credential as every reader sees it. There is
// deliberately **no field for the password**, exactly as [GitSource] has none
// for a private key: no read can leak one by forgetting to redact.
type Registry struct {
	ID        string    `json:"id"` // eight hex characters
	OrgID     string    `json:"org_id"`
	Name      string    `json:"name"`
	Server    string    `json:"server"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

// RegistryCredential is the whole of a registry credential, password
// included. It is what the store seals, what [OrgStore.RegistryCredential]
// opens, and what a deploy carries to a host -- in clear, over the agent's
// own authenticated long-poll, for the same reason the resolved variables
// travel that way: nothing on a host can open a ciphertext the hub sealed,
// and `docker login` needs the password itself.
type RegistryCredential struct {
	Server   string `json:"server"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// A registry server is a host, optionally with a port: what `docker login`
// takes and what prefixes an image reference. A scheme, a path, a space or a
// leading dash is refused rather than trimmed.
var registryServerPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:\d{1,5})?$`)

// ValidRegistryServer reports whether s is a registry server `docker login`
// and an image reference can both take. Reject before use; do not sanitise.
func ValidRegistryServer(s string) bool {
	return registryServerPattern.MatchString(s)
}

// A registry username is what reaches `docker login --username` as an
// argument of its own and what namespaces an image on the server. Nothing
// that could be read as a flag or as a second path segment.
var registryUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidRegistryUsername reports whether s is a registry username.
func ValidRegistryUsername(s string) bool {
	return registryUsernamePattern.MatchString(s)
}

// Valid reports whether c is a credential a deploy could log in with. The
// password is checked for the characters that would make it something other
// than one value on stdin, and for nothing else: a password is whatever the
// registry issued.
func (c RegistryCredential) Valid() bool {
	return ValidRegistryServer(c.Server) && ValidRegistryUsername(c.Username) &&
		c.Password != "" && !strings.ContainsAny(c.Password, "\n\r\x00")
}

// BuildImageRepository is where a build host pushes an application's image:
// the registry's server, the namespace its username gives, and a repository
// named after the application id -- which cannot be renamed and cannot hold a
// path separator, so two applications can never push to one repository.
//
// The hub and the agent both build the reference from this, and the tag the
// commit is appended as is what makes a rollback by digest still mean
// something: one commit, one image.
func BuildImageRepository(server, username, applicationID string) string {
	return server + "/" + username + "/machinator-" + applicationID
}

// LocalImageRepository is the same thing for a build that never leaves the
// host it runs on: no server and no namespace, because nothing pulls it.
func LocalImageRepository(applicationID string) string {
	return "machinator/" + applicationID
}
