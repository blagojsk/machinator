package model

// TunnelProvider names how a host without a public address is reached.
type TunnelProvider string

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
