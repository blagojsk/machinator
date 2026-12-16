package model

import (
	"errors"
	"math"
	"testing"
)

func TestRuntimeSettingsValidate(t *testing.T) {
	t.Parallel()

	validService := ServiceSettings{
		Healthcheck: &Healthcheck{
			Test:            []string{"curl", "-f", "http://localhost/health"},
			IntervalSeconds: 30,
			TimeoutSeconds:  5,
			Retries:         3,
		},
		Restart: RestartAlways,
		CPUs:    1.5,
		Memory:  536870912,
		Ports:   []string{"8080:80", "9090:90/udp"},
		Volumes: []string{"data:/var/lib/data", "/srv/app:/app:ro"},
		Labels:  map[string]string{"com.example.owner": "ops"},
		Extra:   map[string]any{"deploy": map[string]any{"replicas": 2}},
	}

	tests := []struct {
		name     string
		settings RuntimeSettings
		wantErr  bool
	}{
		{
			name:     "a full valid settings object",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{"web": validService}},
		},
		{
			name:     "an invalid service name",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{"-bad": {}}},
			wantErr:  true,
		},
		{
			name: "an unknown restart policy",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Restart: "sometimes"},
			}},
			wantErr: true,
		},
		{
			name: "negative cpus",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {CPUs: -1},
			}},
			wantErr: true,
		},
		{
			name: "NaN cpus",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {CPUs: math.NaN()},
			}},
			wantErr: true,
		},
		{
			name: "cpus over 1024",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {CPUs: 2000},
			}},
			wantErr: true,
		},
		{
			name: "a port that is not host:container",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Ports: []string{"8080"}},
			}},
			wantErr: true,
		},
		{
			name: "a port with a non-numeric side",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Ports: []string{"abc:80"}},
			}},
			wantErr: true,
		},
		{
			name: "a port with an out-of-range side",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Ports: []string{"70000:80"}},
			}},
			wantErr: true,
		},
		{
			name: "a port with a protocol other than tcp/udp",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Ports: []string{"8080:80/http"}},
			}},
			wantErr: true,
		},
		{
			name: "a volume with a relative source",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Volumes: []string{"relative/path:/data"}},
			}},
			wantErr: true,
		},
		{
			name: "a volume whose container path is not absolute",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Volumes: []string{"data:relative"}},
			}},
			wantErr: true,
		},
		{
			name: "a volume with a bad third field",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Volumes: []string{"data:/data:rx"}},
			}},
			wantErr: true,
		},
		{
			name: "a label key with a space",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Labels: map[string]string{"a b": "value"}},
			}},
			wantErr: true,
		},
		{
			name: "a label value containing a newline",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Labels: map[string]string{"key": "line one\nline two"}},
			}},
			wantErr: true,
		},
		{
			name: `an extra key that is one of the modelled keys ("ports")`,
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Extra: map[string]any{"ports": []any{}}},
			}},
			wantErr: true,
		},
		{
			name: "an extra key that is not a compose key",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Extra: map[string]any{"Not-A-Key!": 1}},
			}},
			wantErr: true,
		},
		{
			name: "a healthcheck with an empty test",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Healthcheck: &Healthcheck{Test: []string{}}},
			}},
			wantErr: true,
		},
		{
			name: `a healthcheck whose first element is "CMD"`,
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Healthcheck: &Healthcheck{Test: []string{"CMD", "curl", "-f", "http://x"}}},
			}},
			wantErr: true,
		},
		{
			name: `a healthcheck whose first element is "CMD-SHELL"`,
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Healthcheck: &Healthcheck{Test: []string{"CMD-SHELL", "curl -f http://x"}}},
			}},
			wantErr: true,
		},
		{
			name: "a healthcheck with negative retries",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{
				"web": {Healthcheck: &Healthcheck{Test: []string{"curl"}, Retries: -1}},
			}},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.settings.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want an error")
				}
				if !errors.Is(err, ErrInvalidSettings) {
					t.Errorf("Validate() error = %v, want it to wrap ErrInvalidSettings", err)
				}
				return
			}
			if err != nil {
				t.Errorf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestValidArgv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		argv    []string
		wantErr bool
	}{
		{"a normal argv", []string{"curl", "-f", "http://localhost"}, false},
		{"empty", []string{}, true},
		{"an empty first element", []string{"", "x"}, true},
		{"a first element starting with -", []string{"-x"}, true},
		{"an element containing a newline", []string{"echo", "a\nb"}, true},
		{"an element containing a NUL", []string{"echo", "a\x00b"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidArgv(tt.argv)
			if tt.wantErr && err == nil {
				t.Errorf("ValidArgv(%v) = nil, want an error", tt.argv)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidArgv(%v) = %v, want nil", tt.argv, err)
			}
		})
	}
}

func TestValidPortMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		port    string
		wantErr bool
	}{
		{"a plain tcp mapping", "8080:80", false},
		{"an explicit protocol", "9090:90/udp", false},
		{"missing the colon", "8080", true},
		{"a non-numeric side", "abc:80", true},
		{"an out-of-range side", "70000:80", true},
		{"an unknown protocol", "8080:80/http", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidPortMapping(tt.port)
			if tt.wantErr && err == nil {
				t.Errorf("ValidPortMapping(%q) = nil, want an error", tt.port)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidPortMapping(%q) = %v, want nil", tt.port, err)
			}
		})
	}
}

func TestValidVolumeMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		volume  string
		wantErr bool
	}{
		{"a named volume", "data:/var/lib/data", false},
		{"an absolute host path with :ro", "/srv/app:/app:ro", false},
		{"a relative source", "relative/path:/data", true},
		{"a non-absolute container path", "data:relative", true},
		{"a bad third field", "data:/data:rx", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidVolumeMapping(tt.volume)
			if tt.wantErr && err == nil {
				t.Errorf("ValidVolumeMapping(%q) = nil, want an error", tt.volume)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidVolumeMapping(%q) = %v, want nil", tt.volume, err)
			}
		})
	}
}

func TestVolumeSource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		mapping    string
		wantSource string
		wantNamed  bool
	}{
		{"a named volume", "data:/x", "data", true},
		{"an absolute host path", "/srv/x:/y", "/srv/x", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source, named := VolumeSource(tt.mapping)
			if source != tt.wantSource || named != tt.wantNamed {
				t.Errorf("VolumeSource(%q) = (%q, %v), want (%q, %v)",
					tt.mapping, source, named, tt.wantSource, tt.wantNamed)
			}
		})
	}
}

func TestRuntimeSettingsEmpty(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		settings RuntimeSettings
		want     bool
	}{
		{"no services at all", RuntimeSettings{}, true},
		{
			// A service key with nothing under it renders nothing, so it is
			// nothing: an override saying only "web:" is a service mapped to
			// null, which compose refuses.
			name:     "a service named with no setting on it",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{"web": {}}},
			want:     true,
		},
		{
			name:     "a service with one setting",
			settings: RuntimeSettings{Services: map[string]ServiceSettings{"web": {Restart: RestartAlways}}},
			want:     false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.settings.Empty(); got != tt.want {
				t.Errorf("Empty() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRuntimeSettingsServiceNames(t *testing.T) {
	t.Parallel()

	settings := RuntimeSettings{Services: map[string]ServiceSettings{
		"web":    {},
		"api":    {},
		"worker": {},
	}}
	want := []string{"api", "web", "worker"}

	got := settings.ServiceNames()
	if len(got) != len(want) {
		t.Fatalf("ServiceNames() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ServiceNames()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
