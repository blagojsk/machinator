package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// listProjectMembersIn is list_project_members's argument.
type listProjectMembersIn struct {
	Project string `json:"project,omitempty" jsonschema:"narrow the list to one project, by name or id"`
}

const descListProjectMembers = "List who holds a role on which project: the grants that narrow an operator or a " +
	"viewer of the organization to the projects named. An owner or admin reaches every project and is not listed. " +
	"Needs a caller that reaches every project."

// listProjectMembers returns the grants, narrowed by project.
func (t *toolset) listProjectMembers(ctx context.Context, _ *mcp.CallToolRequest, in listProjectMembersIn) (*mcp.CallToolResult, []model.ProjectMember, error) {
	grants, err := t.svc.ProjectMembers(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	return nil, grants, nil
}

// grantProjectAccessIn is grant_project_access's argument.
type grantProjectAccessIn struct {
	Project string     `json:"project" jsonschema:"the project's name or id"`
	User    string     `json:"user" jsonschema:"the member's email or id; list_project_members shows who holds a grant"`
	Role    model.Role `json:"role" jsonschema:"admin, operator or viewer; the member holds the weaker of this and their role in the organization"`
}

const descGrantProjectAccess = "Give a member of the organization a role on one project, replacing the one they " +
	"held there. Requires the act scope and a caller that reaches every project, and records an action event naming " +
	"the caller. The role owner cannot be granted."

// grantProjectAccess checks the act scope and stores one grant.
func (t *toolset) grantProjectAccess(ctx context.Context, _ *mcp.CallToolRequest, in grantProjectAccessIn) (*mcp.CallToolResult, model.ProjectMember, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.ProjectMember{}, err
	}
	grant, _, err := t.svc.GrantProjectAccess(ctx, t.caller(ctx), in.Project, in.User, in.Role)
	if err != nil {
		return nil, model.ProjectMember{}, t.requestErr(err, fmt.Sprintf("project %q", in.Project))
	}
	return nil, grant, nil
}

// revokeProjectAccessIn is revoke_project_access's argument.
type revokeProjectAccessIn struct {
	Project string `json:"project" jsonschema:"the project's name or id"`
	User    string `json:"user" jsonschema:"the member's email or id"`
}

const descRevokeProjectAccess = "Take a member's grant on one project away. Requires the act scope and a caller that " +
	"reaches every project, and records an action event naming the caller."

// revokeProjectAccess checks the act scope and removes one grant.
func (t *toolset) revokeProjectAccess(ctx context.Context, _ *mcp.CallToolRequest, in revokeProjectAccessIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.RevokeProjectAccess(ctx, t.caller(ctx), in.Project, in.User); err != nil {
		return nil, struct{}{}, t.requestErr(err, fmt.Sprintf("project %q", in.Project))
	}
	return nil, struct{}{}, nil
}
