package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoleInIsTheWeakerOfTheTwo(t *testing.T) {
	tests := []struct {
		org, grant, want Role
	}{
		{RoleOperator, RoleAdmin, RoleOperator},
		{RoleOperator, RoleOperator, RoleOperator},
		{RoleOperator, RoleViewer, RoleViewer},
		{RoleViewer, RoleAdmin, RoleViewer},
		{RoleViewer, RoleOperator, RoleViewer},
		{RoleViewer, RoleViewer, RoleViewer},
		{RoleAdmin, RoleViewer, RoleViewer},
		{RoleAdmin, RoleAdmin, RoleAdmin},
	}
	for _, tc := range tests {
		t.Run(string(tc.org)+"+"+string(tc.grant), func(t *testing.T) {
			if got := WeakerRole(tc.org, tc.grant); got != tc.want {
				t.Fatalf("WeakerRole = %q, want %q", got, tc.want)
			}
			if tc.org == RoleAdmin {
				return
			}
			reach := CombineGrants(tc.org, map[string]Role{"p1": tc.grant})
			if got := reach.RoleIn("p1"); got != tc.want {
				t.Fatalf("RoleIn = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReachReaches(t *testing.T) {
	tests := []struct {
		name    string
		reach   Reach
		project string
		want    bool
	}{
		{"zero reaches nothing", Reach{}, "p1", false},
		{"everything", ReachAll(), "anything", true},
		{"one project, that one", ReachProjects(map[string]Role{"p1": RoleViewer}), "p1", true},
		{"one project, another", ReachProjects(map[string]Role{"p1": RoleViewer}), "p2", false},
		{"owner reaches everything", CombineGrants(RoleOwner, nil), "p2", true},
		{"operator with no grant", CombineGrants(RoleOperator, nil), "p1", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.reach.Reaches(tc.project); got != tc.want {
				t.Fatalf("Reaches(%q) = %v, want %v", tc.project, got, tc.want)
			}
			if !tc.want && tc.reach.RoleIn(tc.project) != "" {
				t.Fatalf("RoleIn(%q) = %q, want empty", tc.project, tc.reach.RoleIn(tc.project))
			}
		})
	}
}

func TestGrantRole(t *testing.T) {
	tests := []struct {
		role Role
		ok   bool
	}{
		{RoleAdmin, true}, {RoleOperator, true}, {RoleViewer, true}, {RoleOwner, false}, {"", false}, {"root", false},
	}
	for _, tc := range tests {
		t.Run(string(tc.role), func(t *testing.T) {
			if err := GrantRole(tc.role); (err == nil) != tc.ok {
				t.Fatalf("GrantRole(%q) = %v, want ok=%v", tc.role, err, tc.ok)
			}
		})
	}
}

func TestTokenWithoutProjectEncodesEmptyProjectID(t *testing.T) {
	out, err := json.Marshal(Token{Name: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"project_id":""`) {
		t.Fatalf("token encodes as %s", out)
	}
}
