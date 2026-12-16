package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestValidPreviewLabel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		label string
		want  bool
	}{
		{"login", true},
		{"a", true},
		{"a-b", true},
		{"Feature_X", false},
		{"-x", false},
		{"x-", false},
		{"pr-12", false},
		{"pr-x", true},
		{strings.Repeat("a", 20), true},
		{strings.Repeat("a", 21), false},
		{"", false},
		{"../x", false},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			if got := ValidPreviewLabel(tt.label); got != tt.want {
				t.Errorf("ValidPreviewLabel(%q) = %v, want %v", tt.label, got, tt.want)
			}
		})
	}
}

func TestPreviewName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		base    string
		kind    PreviewKind
		number  int
		label   string
		want    string
		wantErr bool
	}{
		{name: "pull request", base: "web", kind: PreviewPullRequest, number: 12, want: "web-pr-12"},
		{name: "branch", base: "web", kind: PreviewBranch, label: "login", want: "web-login"},
		{name: "zero", base: "web", kind: PreviewPullRequest, number: 0, wantErr: true},
		{name: "negative", base: "web", kind: PreviewPullRequest, number: -3, wantErr: true},
		{name: "eleven digits", base: "web", kind: PreviewPullRequest, number: 10000000000, wantErr: true},
		{name: "ten digits", base: "web", kind: PreviewPullRequest, number: 1000000000, want: "web-pr-1000000000"},
		{name: "bad label", base: "web", kind: PreviewBranch, label: "Feature_X", wantErr: true},
		{name: "number-like label", base: "web", kind: PreviewBranch, label: "pr-12", wantErr: true},
		{name: "upper-case base", base: "Web", kind: PreviewPullRequest, number: 1, wantErr: true},
		{name: "too long", base: strings.Repeat("a", 60), kind: PreviewPullRequest, number: 12, wantErr: true},
		{name: "unknown kind", base: "web", kind: "tag", number: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PreviewName(tt.base, tt.kind, tt.number, tt.label)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrInvalidPreview) {
				t.Errorf("err = %v, want ErrInvalidPreview", err)
			}
			if got != tt.want {
				t.Errorf("name = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPreviewSettingsValidate(t *testing.T) {
	t.Parallel()
	if err := DefaultPreviewSettings().Validate(); err != nil {
		t.Fatalf("the defaults are refused: %v", err)
	}
	tests := []struct {
		name   string
		change func(*PreviewSettings)
	}{
		{"max_count 0", func(s *PreviewSettings) { s.MaxCount = 0 }},
		{"max_count 21", func(s *PreviewSettings) { s.MaxCount = 21 }},
		{"max_age_days 0", func(s *PreviewSettings) { s.MaxAgeDays = 0 }},
		{"max_age_days 91", func(s *PreviewSettings) { s.MaxAgeDays = 91 }},
		{"cpus 0", func(s *PreviewSettings) { s.CPUs = 0 }},
		{"cpus 65", func(s *PreviewSettings) { s.CPUs = 65 }},
		{"memory 16777215", func(s *PreviewSettings) { s.Memory = 16777215 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := DefaultPreviewSettings()
			tt.change(&s)
			if err := s.Validate(); !errors.Is(err, ErrInvalidPreview) {
				t.Errorf("Validate() = %v, want ErrInvalidPreview", err)
			}
		})
	}
	edges := DefaultPreviewSettings()
	edges.MaxCount, edges.MaxAgeDays, edges.CPUs, edges.Memory = 20, 90, 64, 16777216
	if err := edges.Validate(); err != nil {
		t.Errorf("the upper edges are refused: %v", err)
	}
}

func TestPreviewSettingsFor(t *testing.T) {
	t.Parallel()
	const gib = 1 << 30
	base := RuntimeSettings{Services: map[string]ServiceSettings{
		"web": {
			Ports:   []string{"8080:80"},
			Volumes: []string{"/data:/data", "./x:/y", "data:/var/lib/x", "cache:/c:ro"},
			CPUs:    4, Memory: gib, Restart: RestartAlways,
			Labels: map[string]string{"a": "b"},
		},
		"worker": {CPUs: 0.25},
	}}
	t.Run("compose keeps its service names and caps the named ones", func(t *testing.T) {
		got := PreviewSettingsFor(base, "web", "web-pr-12", KindCompose, 1, 512<<20)
		web, ok := got.Services["web"]
		if !ok || got.Services["web-pr-12"].CPUs != 0 {
			t.Fatalf("services = %v, want web kept and no web-pr-12", got.ServiceNames())
		}
		if len(web.Ports) != 0 {
			t.Errorf("ports = %v, want none", web.Ports)
		}
		if want := []string{"data:/var/lib/x", "cache:/c:ro"}; !reflect.DeepEqual(web.Volumes, want) {
			t.Errorf("volumes = %v, want %v", web.Volumes, want)
		}
		if web.CPUs != 1 || web.Memory != 512<<20 {
			t.Errorf("web caps = %v and %d, want 1 and 536870912", web.CPUs, web.Memory)
		}
		if worker := got.Services["worker"]; worker.CPUs != 0.25 || worker.Memory != 512<<20 {
			t.Errorf("worker = %+v, want the smaller cpus kept and the memory capped", worker)
		}
		if web.Restart != RestartAlways || web.Labels["a"] != "b" {
			t.Errorf("web lost what is not capped: %+v", web)
		}
	})
	t.Run("a generated application's service is renamed", func(t *testing.T) {
		got := PreviewSettingsFor(base, "web", "web-pr-12", KindDockerfile, 1, 512<<20)
		if _, ok := got.Services["web"]; ok {
			t.Errorf("the base's service name is still there: %v", got.ServiceNames())
		}
		if got.Services["web-pr-12"].CPUs != 1 {
			t.Errorf("renamed service = %+v", got.Services["web-pr-12"])
		}
	})
	t.Run("a generated application with no settings still gets its cap", func(t *testing.T) {
		got := PreviewSettingsFor(RuntimeSettings{}, "api", "api-pr-7", KindStatic, 2, 1<<29)
		if svc := got.Services["api-pr-7"]; svc.CPUs != 2 || svc.Memory != 1<<29 {
			t.Errorf("service = %+v", svc)
		}
	})
	t.Run("a compose application with no settings stays empty", func(t *testing.T) {
		if got := PreviewSettingsFor(RuntimeSettings{}, "web", "web-pr-1", KindCompose, 1, 1<<29); !got.Empty() {
			t.Errorf("settings = %+v, want none", got)
		}
	})
	t.Run("the base is not touched", func(t *testing.T) {
		PreviewSettingsFor(base, "web", "web-pr-12", KindCompose, 1, 1<<20)
		if len(base.Services["web"].Ports) != 1 || base.Services["web"].CPUs != 4 {
			t.Errorf("the base changed: %+v", base.Services["web"])
		}
	})
}

func TestPreviewEncoding(t *testing.T) {
	t.Parallel()
	body, err := json.Marshal(Preview{})
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(body, &keys); err != nil {
		t.Fatal(err)
	}
	if v, ok := keys["application_id"]; !ok || v != "" {
		t.Errorf(`application_id = %v (present %v), want ""`, v, ok)
	}
	for _, internal := range []string{"repository", "attempts", "claimed_at", "downed_at"} {
		if _, ok := keys[internal]; ok {
			t.Errorf("%q is encoded; it is the hub's own", internal)
		}
	}
	body, _ = json.Marshal(Application{})
	if !strings.Contains(string(body), `"preview_of":""`) {
		t.Errorf("an application that is no preview must marshal preview_of as an empty string: %s", body)
	}
}

func TestPreviewVocabulary(t *testing.T) {
	t.Parallel()
	for _, s := range []PreviewStatus{PreviewActive, PreviewRemoving, PreviewDismissed, PreviewExpired} {
		if !s.Valid() {
			t.Errorf("%q should be a status", s)
		}
	}
	if PreviewStatus("gone").Valid() || PreviewKind("tag").Valid() || PreviewRemovalReason("x").Valid() {
		t.Error("an unknown value passed")
	}
	if !PreviewActive.Live() || !PreviewRemoving.Live() || PreviewDismissed.Live() || PreviewExpired.Live() {
		t.Error("Live is only active and removing")
	}
	if !RemovalNone.Valid() || !RemovalDisabled.Valid() || !PreviewPullRequest.Valid() || !PreviewBranch.Valid() {
		t.Error("a known value was refused")
	}
	if !RemoveApplication.Valid() {
		t.Error("remove_application is not a command kind")
	}
}
