package model

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidVersion(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"v0.3.1", true},
		{"0.3.1", true},
		{"v1.0.0", true},
		{"v10.20.30", true},
		{"", false},
		{"v0.3", false},
		{"v0.3.1.1", false},
		{"v0.3.1-rc1", false},
		{"latest", false},
		{"v0.3.1; rm -rf /", false},
		{"v0.3.1 ", false},
		{" v0.3.1", false},
		{"v-0.3.1", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := ValidVersion(tt.in); got != tt.want {
				t.Errorf("ValidVersion(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizeVersion(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"v0.3.1", "0.3.1"},
		{"0.3.1", "0.3.1"},
		{"", ""},
		{"v", ""},
		// Only a leading "v" is stripped: this is not a general trim, so
		// anything else that happens to start with one is left alone.
		{"version", "ersion"},
		// What a build off a tag answers stays unequal to the tag once both sides are normalized.
		{"0.3.1+dirty", "0.3.1+dirty"},
		{"0.3.2-0.20261222101500-0123456789ab", "0.3.2-0.20261222101500-0123456789ab"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := NormalizeVersion(tt.in); got != tt.want {
				t.Errorf("NormalizeVersion(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// A domain reaches Caddy as a site address, so nothing here can be mistaken
// for a directive, a scheme or a port: reject before use, never sanitise.
func TestValidDomain(t *testing.T) {
	tests := []struct {
		name string
		s    string
		want bool
	}{
		{"an ordinary public name", "app.example.com", true},
		{"a bare name with no dot", "localhost", true},
		{"upper case is refused", "App.example.com", false},
		{"empty", "", false},
		{"a label starting with a hyphen", "-app.example.com", false},
		{"a label ending with a hyphen", "app-.example.com", false},
		{"over 253 characters", strings.Repeat("a", 250) + ".com", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidDomain(tt.s); got != tt.want {
				t.Errorf("ValidDomain(%q) = %v, want %v", tt.s, got, tt.want)
			}
		})
	}
}

// TestTheCommandKindsAreTheLogKinds parses model.go, so a kind added to the vocabulary fails here.
func TestTheCommandKindsAreTheLogKinds(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "model.go", nil, 0)
	if err != nil {
		t.Fatalf("parse model.go: %v", err)
	}
	var declared []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			id, ok := vs.Type.(*ast.Ident)
			if !ok || id.Name != "CommandKind" {
				continue
			}
			for _, v := range vs.Values {
				if lit, ok := v.(*ast.BasicLit); ok {
					declared = append(declared, strings.Trim(lit.Value, `"`))
				}
			}
		}
	}
	want := []string{"unit_logs", "container_logs", "stream_unit_logs", "stream_container_logs"}
	if !slices.Equal(declared, want) {
		t.Errorf("model.go declares the kinds %v, want %v", declared, want)
	}
}

func TestOSUpdatesJSON(t *testing.T) {
	since := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		report Report
		want   []string
		absent []string
	}{
		{"absent is omitted", Report{}, nil, []string{`"os_updates"`}},
		{
			"both times unset are null and no packages is []",
			Report{OSUpdates: &OSUpdates{Pending: new(3), RebootPackages: []string{}}},
			[]string{`"security_since":null`, `"reboot_required_since":null`, `"reboot_packages":[]`}, nil,
		},
		{
			"unknown counts are null",
			Report{OSUpdates: &OSUpdates{RebootPackages: []string{}}},
			[]string{`"pending":null`, `"security":null`, `"checked_at":null`}, nil,
		},
		{
			"times and packages",
			Report{OSUpdates: &OSUpdates{
				Pending: new(12), Security: new(5), SecuritySince: &since, RebootRequiredSince: &since,
				RebootPackages: []string{"linux-image-6.8.0-50-generic"},
			}},
			[]string{`"pending":12`, `"security":5`, `"security_since":"2026-12-01T04:00:00Z"`,
				`"reboot_packages":["linux-image-6.8.0-50-generic"]`}, nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.report)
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
			var back Report
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if !reflect.DeepEqual(back, tt.report) {
				t.Errorf("round trip = %+v, want %+v", back, tt.report)
			}
		})
	}
}

func TestReportCertificatesJSON(t *testing.T) {
	after := time.Date(2027, 3, 1, 4, 5, 6, 0, time.UTC)
	tests := []struct {
		name    string
		in      []Certificate
		wire    string
		wantNil bool
	}{
		{"none listed is []", []Certificate{}, `"certificates":[]`, false},
		{"unsaid is null", nil, `"certificates":null`, true},
		{"entries", []Certificate{
			{Name: "a.example.net", NotAfter: &after},
			{Name: "b.example.net", Error: "refused"},
		}, `"not_after":"2027-03-01T04:05:06Z"`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(Report{Certificates: tt.in})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), tt.wire) {
				t.Errorf("wire %s does not contain %s", raw, tt.wire)
			}
			var back Report
			if err := json.Unmarshal(raw, &back); err != nil {
				t.Fatal(err)
			}
			if (back.Certificates == nil) != tt.wantNil || len(back.Certificates) != len(tt.in) {
				t.Fatalf("round trip = %#v, want %#v", back.Certificates, tt.in)
			}
			for i, c := range back.Certificates {
				w := tt.in[i]
				if c.Name != w.Name || c.Error != w.Error || (c.NotAfter == nil) != (w.NotAfter == nil) ||
					(c.NotAfter != nil && !c.NotAfter.Equal(*w.NotAfter)) {
					t.Errorf("entry %d = %+v, want %+v", i, c, w)
				}
			}
		})
	}
}

// actsOf100 is every command kind of 1.0.0 that changed a host, as its hub sent them.
var actsOf100 = []CommandKind{
	"restart_unit", "start_unit", "stop_unit", "enable_unit", "disable_unit", "restart_container",
	"start_container", "stop_container", "start_stack", "stop_stack", "restart_stack", "docker_prune",
	"deploy_application", "rollback_application", "build_application", "remove_application",
	"run_application_task", "configure_proxy", "configure_engines", "configure_tunnel", "configure_relay",
	"backup_database", "restore_database", "save_database", "remove_database", "self_update", "open_terminal",
}

func TestCommandKindReadOnly(t *testing.T) {
	for kind, streams := range map[CommandKind]bool{
		UnitLogs: false, ContainerLogs: false, StreamUnitLogs: true, StreamContainerLogs: true,
	} {
		if !kind.ReadOnly() || kind.Streams() != streams {
			t.Errorf("%q: ReadOnly() = %v, Streams() = %v, want true and %v", kind, kind.ReadOnly(), kind.Streams(), streams)
		}
	}
	for _, kind := range append(slices.Clone(actsOf100), "", "made_up") {
		if kind.ReadOnly() || kind.Streams() {
			t.Errorf("%q: ReadOnly() = %v, Streams() = %v, want neither", kind, kind.ReadOnly(), kind.Streams())
		}
	}
}

// TestDecodesTheWireOfTheFirstRelease reads a report, a command and a result with every field set, as the types of the
// released 1.0.0 encoded them. What only its acts and its engine metrics used is ignored, and every other field is
// written back unchanged.
func TestDecodesTheWireOfTheFirstRelease(t *testing.T) {
	for _, tc := range []struct {
		name string
		into any
		gone []string
	}{
		{"report", &Report{}, []string{"engines", "engines_revision"}},
		{"command", &Command{}, []string{"deploy", "proxy", "engines", "tunnel", "relay", "backup", "task", "terminal"}},
		{"result", &CommandResult{}, []string{"commit", "image_set", "config_hash", "size_bytes", "stack_revision"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", tc.name+"_1.0.0.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, tc.into); err != nil {
				t.Fatal(err)
			}
			back, err := json.Marshal(tc.into)
			if err != nil {
				t.Fatal(err)
			}
			var got, want map[string]any
			if err := errors.Join(json.Unmarshal(back, &got), json.Unmarshal(raw, &want)); err != nil {
				t.Fatal(err)
			}
			for _, key := range tc.gone {
				if _, ok := want[key]; !ok {
					t.Errorf("the fixture has no %q", key)
				}
				delete(want, key)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("came back as\n%v\nwant\n%v", got, want)
			}
		})
	}
}
