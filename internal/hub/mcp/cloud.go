package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/model"
)

const descListCloudServers = "List the organization's cloud-provisioned servers -- created at Hetzner Cloud or " +
	"DigitalOcean by provision_server -- with their status and address. A deleted server keeps its row with " +
	"status deleted, so this is the history as well as the current fleet."

// listCloudServers returns every server the organization has ever
// provisioned, deleted ones included.
func (t *toolset) listCloudServers(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.CloudServer, error) {
	servers, err := t.svc.ListCloudServers(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "cloud servers")
	}
	return nil, servers, nil
}

// provisionServerIn is provision_server's argument.
type provisionServerIn struct {
	Credential  string `json:"credential" jsonschema:"the cloud credential's id or name, as set up with mach cloud credential add"`
	Name        string `json:"name" jsonschema:"the server's name, and the machinator host name it will report as"`
	Region      string `json:"region" jsonschema:"the provider's own region or location id, from mach cloud options"`
	Size        string `json:"size" jsonschema:"the provider's own server type or size id, from mach cloud options"`
	Image       string `json:"image" jsonschema:"the provider's own image id, from mach cloud options"`
	Project     string `json:"project,omitempty" jsonschema:"optional: the project's id or name to place the server in; needs the operator role in it"`
	Environment string `json:"environment,omitempty" jsonschema:"optional: the environment's id or name in that project; needs project"`
}

const descProvisionServer = "Create a server at the credential's cloud provider, with the machinator agent " +
	"installed by cloud-init so it reports to this hub on first boot. Requires the act scope and records an " +
	"action event naming the caller. The returned server is still \"creating\" -- poll list_cloud_servers or " +
	"list_hosts for it to come online, which can take a minute or more. Naming a project and an environment records " +
	"where the server is for; it needs the operator role in that project." + progressSentence

// provisionServer checks the act scope and creates a server.
func (t *toolset) provisionServer(ctx context.Context, req *mcp.CallToolRequest, in provisionServerIn) (*mcp.CallToolResult, model.CloudServer, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CloudServer{}, err
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	server, err := t.svc.ProvisionServer(ctx, t.caller(ctx), hub.ProvisionRequest{
		Credential: in.Credential, Name: in.Name, Region: in.Region, Size: in.Size, Image: in.Image,
		Project: in.Project, Environment: in.Environment,
	})
	if err != nil {
		return nil, model.CloudServer{}, t.toolErr(err, fmt.Sprintf("server %q", in.Name))
	}
	return nil, t.followServer(ctx, progress, server), nil
}

// deleteServerIn is delete_server's argument.
type deleteServerIn struct {
	Server string `json:"server" jsonschema:"the cloud server's id or name, as returned by list_cloud_servers"`
}

const descDeleteServer = "Delete a cloud-provisioned server at its provider and remove the machinator host it " +
	"reported as. Requires the act scope and records an action event naming the caller. This is irreversible: " +
	"the provider destroys the machine."

// deleteServer checks the act scope and deletes a server.
func (t *toolset) deleteServer(ctx context.Context, _ *mcp.CallToolRequest, in deleteServerIn) (*mcp.CallToolResult, model.CloudServer, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CloudServer{}, err
	}
	if err := t.svc.DeleteServer(ctx, t.caller(ctx), in.Server); err != nil {
		return nil, model.CloudServer{}, t.toolErr(err, fmt.Sprintf("server %q", in.Server))
	}
	server, err := t.svc.ResolveCloudServer(ctx, t.caller(ctx), in.Server)
	if err != nil {
		return nil, model.CloudServer{}, t.toolErr(err, fmt.Sprintf("server %q", in.Server))
	}
	return nil, server, nil
}

const descRebootServer = "Ask a running cloud-provisioned server's provider for a soft reboot, for a host whose " +
	"agent has stopped answering. Requires the act scope and records an action event naming the caller. The host " +
	"goes offline and returns; the provider may accept the call and the machine ignore it."

// rebootServer checks the act scope and reboots a server at its provider.
func (t *toolset) rebootServer(ctx context.Context, _ *mcp.CallToolRequest, in deleteServerIn) (*mcp.CallToolResult, model.CloudServer, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CloudServer{}, err
	}
	server, err := t.svc.RebootServer(ctx, t.caller(ctx), in.Server)
	if err != nil {
		return nil, model.CloudServer{}, t.toolErr(err, fmt.Sprintf("server %q", in.Server))
	}
	return nil, server, nil
}

const descListCloudCredentials = "List the cloud provider accounts the hub holds a credential for. The token is " +
	"never in the result. Use it to find the credential name provision_server takes."

// listCloudCredentials returns every cloud credential.
func (t *toolset) listCloudCredentials(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.CloudCredential, error) {
	creds, err := t.svc.ListCloudCredentials(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "cloud credentials")
	}
	return nil, orEmpty(creds), nil
}

// createCloudCredentialIn is create_cloud_credential's argument. The token
// goes in and never comes out.
type createCloudCredentialIn struct {
	Provider string `json:"provider" jsonschema:"hetzner or digitalocean"`
	Name     string `json:"name" jsonschema:"the credential's name, unique inside the organization"`
	Token    string `json:"token" jsonschema:"the provider's API token; sealed at rest and never returned"`
}

const descCreateCloudCredential = "Store a cloud provider's API token, which provision_server creates servers " +
	"with. Requires the act scope and records an action event naming the caller. The token is sealed at rest " +
	"and is shown again nowhere."

// createCloudCredential checks the act scope and stores one credential.
func (t *toolset) createCloudCredential(ctx context.Context, _ *mcp.CallToolRequest, in createCloudCredentialIn) (*mcp.CallToolResult, model.CloudCredential, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CloudCredential{}, err
	}
	cred, err := t.svc.AddCloudCredential(ctx, t.caller(ctx), model.CloudProvider(in.Provider), in.Name, in.Token)
	if err != nil {
		return nil, model.CloudCredential{}, t.toolErr(err, fmt.Sprintf("cloud credential %q", in.Name))
	}
	return nil, cred, nil
}

// cloudCredentialIn names one cloud credential.
type cloudCredentialIn struct {
	Credential string `json:"credential" jsonschema:"the credential's id or name, as list_cloud_credentials returns it"`
}

const descDeleteCloudCredential = "Delete a cloud credential. Requires the act scope and records an action event " +
	"naming the caller. Only the hub's record goes: a server provisioned with it stays at its provider."

// deleteCloudCredential checks the act scope and removes one credential.
func (t *toolset) deleteCloudCredential(ctx context.Context, _ *mcp.CallToolRequest, in cloudCredentialIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteCloudCredential(ctx, t.caller(ctx), in.Credential); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("cloud credential %q", in.Credential))
	}
	return nil, struct{}{}, nil
}

// cloudOptions is cloud_credential_options' answer: what the credential's own
// provider will accept, each list empty and never null when it offers none.
type cloudOptions struct {
	Regions []cloud.Option `json:"regions"`
	Sizes   []cloud.Option `json:"sizes"`
	Images  []cloud.Option `json:"images"`
}

const descCloudCredentialOptions = "List the regions, sizes and images a credential's provider will accept, by " +
	"the ids provision_server takes."

// cloudCredentialOptions asks the credential's provider what it offers.
func (t *toolset) cloudCredentialOptions(ctx context.Context, _ *mcp.CallToolRequest, in cloudCredentialIn) (*mcp.CallToolResult, cloudOptions, error) {
	regions, sizes, images, err := t.svc.CloudOptions(ctx, t.caller(ctx), in.Credential)
	if err != nil {
		return nil, cloudOptions{}, t.toolErr(err, fmt.Sprintf("cloud credential %q", in.Credential))
	}
	return nil, cloudOptions{Regions: orEmpty(regions), Sizes: orEmpty(sizes), Images: orEmpty(images)}, nil
}

const descGetCloudServer = "Return one cloud-provisioned server, by id or name, deleted ones included."

// getCloudServer resolves one server.
func (t *toolset) getCloudServer(ctx context.Context, _ *mcp.CallToolRequest, in deleteServerIn) (*mcp.CallToolResult, model.CloudServer, error) {
	server, err := t.svc.ResolveCloudServer(ctx, t.caller(ctx), in.Server)
	if err != nil {
		return nil, model.CloudServer{}, t.toolErr(err, fmt.Sprintf("server %q", in.Server))
	}
	return nil, server, nil
}
