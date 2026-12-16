package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func TestProjectMembersRoutes(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	project, _, _ := h.createApp(t, "shop", []string{h.host.ID})
	user, _, err := h.st.CreateUser(ctx, store.NewUser{Email: "pat@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.AddMembership(ctx, h.orgID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	restricted := func(projectID string) string {
		_, secret, err := h.org.CreateToken(ctx, "r-"+projectID, []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, projectID)
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	grant := map[string]string{"user": "pat@example.test", "role": "viewer"}
	tests := []struct {
		name   string
		method string
		path   string
		token  string
		body   any
		want   int
		says   string
	}{
		{"empty list is []", "GET", "/api/project-members", h.readToken, nil, 200, "[]"},
		{"a grant is 201", "POST", "/api/projects/shop/members", h.actToken, grant, 201, ""},
		{"a replaced role is 200", "POST", "/api/projects/shop/members", h.actToken,
			map[string]string{"user": user.ID, "role": "operator"}, 200, ""},
		{"the list shows it", "GET", "/api/project-members?project=shop", h.readToken, nil, 200, "pat@example.test"},
		{"a project that is not there narrows to 404", "GET", "/api/project-members?project=nope", h.readToken, nil, 404, ""},
		{"owner as a role is 400", "POST", "/api/projects/shop/members", h.actToken,
			map[string]string{"user": user.ID, "role": "owner"}, 400, ""},
		{"a read-only token is refused", "POST", "/api/projects/nope/members", h.readToken, grant, 403, "act scope"},
		{"a restricted token is refused with its sentence", "POST", "/api/projects/nope/members", restricted(project.ID), grant, 403,
			"forbidden: token is restricted to a project"},
		{"a user of another organization is 404", "POST", "/api/projects/shop/members", h.actToken,
			map[string]string{"user": "stranger@example.test", "role": "viewer"}, 404, ""},
		{"a project of another organization is 404", "DELETE", "/api/projects/" + h.bOrgID + "/members/pat@example.test", h.actToken, nil, 404, ""},
		{"revoke is 204", "DELETE", "/api/projects/shop/members/pat@example.test", h.actToken, nil, 204, ""},
		{"revoking again is 404", "DELETE", "/api/projects/shop/members/pat@example.test", h.actToken, nil, 404, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.do(tc.method, tc.path, tc.token, tc.body)
			got := body(t, resp)
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tc.want, got)
			}
			if tc.says != "" && !strings.Contains(strings.TrimSpace(got), tc.says) && strings.TrimSpace(got) != tc.says {
				t.Errorf("body = %s, want it to say %q", got, tc.says)
			}
		})
	}
}
