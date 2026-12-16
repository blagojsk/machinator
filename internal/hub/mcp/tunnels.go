package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// The tunnel tools. Thin over Service exactly as the proxy tools are: the two
// that change how a host is reached take the act scope and leave an action
// event, and neither waits for the host to bring a connector up -- what the
// provider was asked for has already happened when one of them returns, and
// how the host took the command arrives as a tunnel_configured or
// tunnel_failed event.

// attachTunnelIn is attach_tunnel's argument: which host, and which of the
// two ways it is reached. Exactly one of credential and relay is given.
type attachTunnelIn struct {
	Host       string `json:"host" jsonschema:"the host to put behind a tunnel, by id or the name it was added with"`
	Credential string `json:"credential,omitempty" jsonschema:"a cloudflare tunnel credential, by id or name, as returned by list_tunnels; omit when relay is given"`
	Relay      string `json:"relay,omitempty" jsonschema:"another host with a public address to relay for this one, by id or name; omit when credential is given"`
}

// detachTunnelIn is detach_tunnel's argument: which host stops being reached
// through one.
type detachTunnelIn struct {
	Host string `json:"host" jsonschema:"the host's id or the name it was added with"`
}

const descListTunnels = "List how hosts with no public address of their own are reached: the organization's " +
	"tunnel credentials, and every host that is attached to one, with the names its tunnel carries. Use this to " +
	"find a credential's id before calling attach_tunnel, or to see which hosts are behind NAT. A token and a " +
	"private key are never returned."

// listTunnels returns the organization's credentials and every attachment.
func (t *toolset) listTunnels(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, model.TunnelListing, error) {
	listing, err := t.svc.Tunnels(ctx, t.caller(ctx))
	if err != nil {
		return nil, model.TunnelListing{}, t.toolErr(err, "tunnels")
	}
	return nil, listing, nil
}

const descAttachTunnel = "Put a host with no public address of its own in front of the internet, either through " +
	"a Cloudflare Tunnel (credential) or through a second machinator host that relays for it (relay). Requires " +
	"the act scope and records an action event naming the caller. With a credential the hub creates the tunnel, " +
	"writes its ingress and its DNS records, and sends the host the connector token; with a relay the hub " +
	"generates a keypair for the pair, installs the public half on the relay, and gives the relay's own proxy a " +
	"route for this host's domains -- so the relay's proxy has to be on first. Bringing the connection up is " +
	"asynchronous: this returns the state immediately and how the host took it arrives as a tunnel_configured " +
	"or tunnel_failed event."

// attachTunnel checks the act scope, resolves the host and whichever of the
// two ways was named, and attaches it.
func (t *toolset) attachTunnel(ctx context.Context, _ *mcp.CallToolRequest, in attachTunnelIn) (*mcp.CallToolResult, model.TunnelState, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.TunnelState{}, err
	}
	if (in.Credential == "") == (in.Relay == "") {
		return nil, model.TunnelState{}, fmt.Errorf("exactly one of credential and relay is required")
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	if in.Relay != "" {
		relay, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Relay)
		if err != nil {
			return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("host %q", in.Relay))
		}
		state, err := t.svc.AttachRelay(ctx, t.caller(ctx), host, relay)
		if err != nil {
			return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("relay %q for %q", in.Relay, host.Name))
		}
		return nil, state, nil
	}
	cred, err := t.svc.ResolveTunnelCredential(ctx, t.caller(ctx), in.Credential)
	if err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("tunnel credential %q", in.Credential))
	}
	state, err := t.svc.AttachTunnel(ctx, t.caller(ctx), host, cred)
	if err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("tunnel %q for %q", in.Credential, host.Name))
	}
	return nil, state, nil
}

const descDetachTunnel = "Stop reaching a host through a tunnel: the host's connector or reverse tunnel is taken " +
	"down, and what was holding it -- the Cloudflare tunnel and its DNS records, or the relay's key and route -- " +
	"is removed. Requires the act scope and records an action event naming the caller. Returns the tunnel state " +
	"as it now reads, which is unattached. The host's own proxy and domains are left exactly as they were: this " +
	"changes how the host is reached, not what it serves."

// detachTunnel checks the act scope, resolves the host, and detaches it.
func (t *toolset) detachTunnel(ctx context.Context, _ *mcp.CallToolRequest, in detachTunnelIn) (*mcp.CallToolResult, model.TunnelState, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.TunnelState{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	if err := t.svc.DetachTunnel(ctx, t.caller(ctx), host); err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("tunnel on host %q", in.Host))
	}
	// Read the host again rather than reusing the one resolved above: the
	// copy this handler holds still names the tunnel it was just detached
	// from, and a state built from it would report the attachment as if
	// nothing had happened.
	host, err = t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	state, err := t.svc.TunnelState(ctx, t.caller(ctx), host)
	if err != nil {
		return nil, model.TunnelState{}, t.toolErr(err, fmt.Sprintf("tunnel on host %q", in.Host))
	}
	return nil, state, nil
}

// createTunnelCredentialIn is create_tunnel_credential's argument. The token
// goes in and never comes out.
type createTunnelCredentialIn struct {
	Provider  string `json:"provider" jsonschema:"cloudflare; a relay's key is generated by attach_tunnel instead"`
	Name      string `json:"name" jsonschema:"the credential's name, unique inside the organization"`
	AccountID string `json:"account_id" jsonschema:"the Cloudflare account id"`
	ZoneID    string `json:"zone_id" jsonschema:"the id of the zone the tunnel's DNS records are written in"`
	Token     string `json:"token" jsonschema:"an API token allowed to manage tunnels and DNS; sealed at rest and never returned"`
}

const descCreateTunnelCredential = "Store a Cloudflare account's credential, which attach_tunnel puts a host " +
	"behind. Requires the act scope and records an action event naming the caller. The token is sealed at rest " +
	"and is shown again nowhere."

// createTunnelCredential checks the act scope and stores one credential.
func (t *toolset) createTunnelCredential(ctx context.Context, _ *mcp.CallToolRequest, in createTunnelCredentialIn) (*mcp.CallToolResult, model.TunnelCredential, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.TunnelCredential{}, err
	}
	cred, err := t.svc.AddTunnelCredential(ctx, t.caller(ctx),
		model.TunnelProvider(in.Provider), in.Name, in.AccountID, in.ZoneID, in.Token)
	if err != nil {
		return nil, model.TunnelCredential{}, t.requestErr(err, fmt.Sprintf("tunnel credential %q", in.Name))
	}
	return nil, cred, nil
}

// deleteTunnelCredentialIn is delete_tunnel_credential's argument.
type deleteTunnelCredentialIn struct {
	Credential string `json:"credential" jsonschema:"the credential's id or name, as list_tunnels returns it"`
}

const descDeleteTunnelCredential = "Delete a tunnel credential. Requires the act scope and records an action " +
	"event naming the caller. It is refused while a host is still reached through it: detach_tunnel first."

// deleteTunnelCredential checks the act scope and removes one credential.
func (t *toolset) deleteTunnelCredential(ctx context.Context, _ *mcp.CallToolRequest, in deleteTunnelCredentialIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteTunnelCredential(ctx, t.caller(ctx), in.Credential); err != nil {
		return nil, struct{}{}, t.requestErr(err, fmt.Sprintf("tunnel credential %q", in.Credential))
	}
	return nil, struct{}{}, nil
}
