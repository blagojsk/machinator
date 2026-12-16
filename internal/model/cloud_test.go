package model

import (
	"encoding/json"
	"testing"
)

func TestCloudServerJSONKeys(t *testing.T) {
	tests := []struct {
		name   string
		server CloudServer
		want   map[string]string
	}{
		{"unplaced", CloudServer{}, map[string]string{"project_id": "", "environment_id": ""}},
		{"placed", CloudServer{ProjectID: "p1", EnvironmentID: "e1"},
			map[string]string{"project_id": "p1", "environment_id": "e1"}},
	}
	before := []string{"id", "org_id", "credential_id", "provider", "provider_id", "name", "region", "size", "image",
		"ipv4", "status", "host_id", "created_at", "deleted_at"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.server)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			for k, want := range tt.want {
				if v, ok := got[k]; !ok || v != want {
					t.Errorf("%s = %v (present %v), want %q", k, v, ok, want)
				}
			}
			for _, k := range before {
				if _, ok := got[k]; !ok {
					t.Errorf("key %q is gone", k)
				}
			}
		})
	}
}
