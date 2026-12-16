package model

import (
	"regexp"
	"time"
)

// A tunnel is how an application on a host with no public address is still
// served. Two ways, one record: a Cloudflare Tunnel, where a container on the
// host holds a connection open to Cloudflare's edge, and a relay, where a
// second machinator host with an address of its own forwards to the first
// over an SSH reverse tunnel. Both keep the agent's own rule -- the host
// connects out and nothing listens on it.

// TunnelProvider names how a host without a public address is reached.
type TunnelProvider string

const (
	// CloudflareTunnel is a Cloudflare Tunnel: the hub creates it through
	// Cloudflare's API and the host runs cloudflared against the token it
	// gets back.
	CloudflareTunnel TunnelProvider = "cloudflare"
	// RelayTunnel is another machinator host: the host behind NAT opens an
	// SSH reverse tunnel to it and the relay's own proxy answers for the
	// domains.
	RelayTunnel TunnelProvider = "relay"
)

// TunnelProviders is every provider, in the order a picker offers them.
var TunnelProviders = []TunnelProvider{CloudflareTunnel, RelayTunnel}

// Valid reports whether p is one of the known providers.
func (p TunnelProvider) Valid() bool {
	for _, known := range TunnelProviders {
		if p == known {
			return true
		}
	}
	return false
}

// TunnelCredential is one way of reaching hosts without a public address, as
// every reader sees it. There is no field for the account token or the
// private key on purpose: an API response, an MCP result and a page all
// encode this type, and material that is not on it cannot be leaked by one of
// them forgetting to redact.
type TunnelCredential struct {
	ID       string         `json:"id"` // eight hex characters
	OrgID    string         `json:"org_id"`
	Provider TunnelProvider `json:"provider"`
	Name     string         `json:"name"` // unique inside the organization
	// PublicKey is a relay credential's public half, the line the relay's
	// authorized_keys carries. It is empty for a Cloudflare credential, which
	// authenticates with a token rather than a key.
	PublicKey string `json:"public_key"`
	// RelayHostID is a relay credential's own: the machinator host that
	// forwards for this one. It is empty for a Cloudflare credential.
	RelayHostID string    `json:"relay_host_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// TunnelCredentialConfig is the sealed half of a tunnel credential:
// everything the hub needs to reach a provider or a relay and nothing
// anything above the store may read back. One struct for both providers
// rather than two, exactly as [GitSourceConfig] is one for its two kinds: the
// column holds one ciphertext, and a provider reads the fields that belong to
// it.
type TunnelCredentialConfig struct {
	// AccountID, ZoneID and APIToken are Cloudflare's: the account a tunnel
	// is created in, the zone its DNS records are written in, and the token
	// both calls are authenticated with.
	AccountID string `json:"account_id,omitempty"`
	ZoneID    string `json:"zone_id,omitempty"`
	APIToken  string `json:"api_token,omitempty"`
	// PrivateKey is a relay credential's own: the private half of the ed25519
	// keypair the hub generated for this pair of hosts, in OpenSSH's format,
	// which is what `ssh -i` reads.
	PrivateKey string `json:"private_key,omitempty"`
}

// TunnelState is a host's tunnel as the API, MCP and the dashboard present
// it: which way it is reached, through what, and the names that reach it.
type TunnelState struct {
	HostID   string         `json:"host_id"`
	Attached bool           `json:"attached"`
	Provider TunnelProvider `json:"provider"`
	// CredentialID and CredentialName name the credential in use, and are
	// empty when nothing is attached.
	CredentialID   string `json:"credential_id"`
	CredentialName string `json:"credential_name"`
	// RelayHostID, RelayHostName and RelaySocket describe the relay -- which
	// host forwards for this one and the socket on it the forward listens on
	// -- and are empty for a Cloudflare tunnel.
	RelayHostID   string `json:"relay_host_id"`
	RelayHostName string `json:"relay_host_name"`
	RelaySocket   string `json:"relay_socket"`
	// Hostname is the public name the tunnel serves -- the host's primary
	// domain, or its first alphabetically when none is marked primary.
	Hostname string `json:"hostname"`
	// Hostnames is every name the tunnel carries, which for Cloudflare is
	// exactly the ingress the hub configured.
	Hostnames []string `json:"hostnames"`
}

// TunnelListing is what list_tunnels and the dashboard answer with: the
// organization's credentials, and every host that has one attached.
type TunnelListing struct {
	Credentials []TunnelCredential `json:"credentials"`
	Hosts       []TunnelState      `json:"hosts"`
}

// TunnelSpec is what a configure_tunnel command carries: everything the host
// needs to hold one connection open, and nothing it has to remember. Like a
// proxy spec it is a snapshot -- Enabled false is the tunnel taken down --
// so an agent that has just restarted needs no state of its own.
//
// The Cloudflare token and the relay private key travel in it, in clear, over
// the agent's own authenticated long-poll: a host cannot open a connection
// with a digest of a credential, exactly as a deploy cannot clone with a
// digest of a deploy key.
type TunnelSpec struct {
	Provider TunnelProvider `json:"provider"`
	Enabled  bool           `json:"enabled"`
	// Token is Cloudflare's own connector token, and Hostnames the ingress
	// the hub configured for it -- carried so the host's log says what it is
	// serving, since the ingress itself is remote-managed.
	Token     string   `json:"token,omitempty"`
	Hostnames []string `json:"hostnames,omitempty"`
	// RelayAddress, RelayUser, RelaySSHPort, RelaySocket and PrivateKey are
	// the relay's: where to connect, as whom, on which port, which socket to
	// ask the relay to listen on, and the key to authenticate with.
	RelayAddress string `json:"relay_address,omitempty"`
	RelayUser    string `json:"relay_user,omitempty"`
	RelaySSHPort int    `json:"relay_ssh_port,omitempty"`
	RelaySocket  string `json:"relay_socket,omitempty"`
	PrivateKey   string `json:"private_key,omitempty"`
	// RelayHostKey is the relay's own SSH host key, as one authorized_keys
	// line, and is what the connection is checked against. It is empty for a
	// relay the hub has never connected to itself -- an agent host, whose key
	// nothing has presented to the hub -- and the agent then pins the key it
	// is offered on the first connection and refuses a different one after.
	RelayHostKey string `json:"relay_host_key,omitempty"`
}

// RelaySpec is what a configure_relay command carries: every public key the
// relay's own machinator-relay user should accept, and nothing else. It is a
// snapshot for the same reason a route set is -- the host writes the whole
// authorized_keys file from it, so a key the hub no longer knows about is
// gone after the next command rather than left behind in a file nobody is
// diffing.
type RelaySpec struct {
	PublicKeys []string `json:"public_keys"`
}

// TunnelTarget and RelayTarget are the targets the two new kinds carry. Each
// acts on the host itself rather than on a unit or a container, and Command
// has one Target for every kind, so these are the constants that fill them
// and pass [ValidName] like every other target.
const (
	TunnelTarget = "tunnel"
	RelayTarget  = "relay"
)

// RelayUser is the account a relay host accepts a reverse tunnel as. It is
// fixed rather than configurable: the installer's --relay creates exactly
// this user with exactly this name, and a name an operator can grep for in
// sshd's own configuration is what makes the arrangement readable.
const RelayUser = "machinator-relay"

// RelayKeyOptions are the authorized_keys options every relay key line
// carries. "restrict" turns everything off and "port-forwarding" turns back
// on the one thing the arrangement needs, which is the order that stays
// correct when OpenSSH adds a capability: a new one arrives disabled.
const RelayKeyOptions = "restrict,port-forwarding"

// The relay's socket. A forward lands on a Unix socket in one fixed
// directory rather than on a port, because the relay's own proxy is a
// container: a port sshd bound to the relay's loopback address would be that
// host's loopback and not the container's, and binding it anywhere a
// container can reach would be a port open on a machine that runs an agent.
// A socket is a file, and a file is mounted.
const (
	// RelaySocketDir is where a relay's forwarded sockets live, on the relay
	// itself. It is fixed rather than configurable for the reason [RelayUser]
	// is: the installer's --relay creates exactly this directory owned by
	// exactly that user, the hub names a socket inside it in a
	// configure_tunnel, and the relay's proxy container mounts it.
	RelaySocketDir = "/var/lib/machinator/relay"
	// RelaySocketMount is where that directory is mounted inside the relay's
	// proxy container, which is the path a relayed route names.
	RelaySocketMount = "/relay"
)

// RelaySocketPath is the socket one host's reverse tunnel listens on, on the
// relay. It is named after the host rather than allocated: a host id is eight
// hex characters and unique across the hub, so the same host always gets the
// same socket, two hosts never collide, and a detach followed by a re-attach
// lands where it did before.
func RelaySocketPath(hostID string) string {
	return RelaySocketDir + "/" + hostID + ".sock"
}

// ValidRelaySocket reports whether s is a socket path this hub would have
// chosen. The agent checks it before asking a relay to listen on it, so a
// path no hub produced never reaches an ssh request -- a path is checked,
// never trimmed into shape.
func ValidRelaySocket(s string) bool { return relaySocketPattern.MatchString(s) }

// relaySocketPattern is exactly what [RelaySocketPath] produces.
var relaySocketPattern = regexp.MustCompile(`^` + regexp.QuoteMeta(RelaySocketDir+"/") + `[0-9a-f]{8}\.sock$`)

// upstreamPattern is the one address shape a route may name instead of a
// compose service: the Unix socket a host behind NAT's reverse tunnel is
// listening on, as Caddy spells one. Nothing else is accepted -- an upstream
// is composed by the hub and never typed by anyone, so the pattern is exactly
// what the hub produces.
var upstreamPattern = regexp.MustCompile(`^unix/` + regexp.QuoteMeta(RelaySocketMount+"/") + `[0-9a-f]{8}\.sock$`)

// ValidUpstream reports whether s is an address a proxy route may be sent to
// in place of a compose service.
func ValidUpstream(s string) bool { return upstreamPattern.MatchString(s) }

// RelayUpstream is the address a relay's own proxy sends a relayed domain to:
// the socket the host behind NAT is forwarding from, by the path the proxy
// container mounts it at.
func RelayUpstream(hostID string) string {
	return "unix/" + RelaySocketMount + "/" + hostID + ".sock"
}
