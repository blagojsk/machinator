package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStackJSON(t *testing.T) {
	tests := []struct {
		name   string
		value  any
		want   []string
		absent []string
	}{
		{
			"no services and no containers are lists",
			Stack{Project: "shop", Owner: StackOwnerDiscovered, State: StackRunning,
				Services: []string{}, Containers: []Container{}},
			[]string{`"services":[]`, `"containers":[]`, `"owner":"discovered"`, `"state":"running"`}, nil,
		},
		{
			"a discovered application without a state has no state key",
			DiscoveredApplication{Name: "shop", Source: "label", Containers: []Container{}},
			nil, []string{`"state"`},
		},
		{
			"a discovered application with a state carries it",
			DiscoveredApplication{Name: "shop", Source: "compose", State: StackPartial, Containers: []Container{}},
			[]string{`"state":"partial"`}, nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.value)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(string(b), w) {
					t.Errorf("%s does not contain %s", b, w)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(string(b), a) {
					t.Errorf("%s contains %s", b, a)
				}
			}
		})
	}
}
