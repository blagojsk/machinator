package model

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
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

func TestPruneTarget(t *testing.T) {
	tests := []struct {
		name    string
		kinds   []PruneKind
		want    string
		wantErr bool
	}{
		{"all alone", []PruneKind{PruneAll}, "all", false},
		{"one kind", []PruneKind{PruneImages}, "images", false},
		{
			"several kinds, reordered into the canonical order",
			[]PruneKind{PruneBuildCache, PruneImages, PruneVolumes},
			"images:volumes:build-cache", false,
		},
		{"duplicates collapse", []PruneKind{PruneImages, PruneImages}, "images", false},
		{"empty is refused", nil, "", true},
		{"an unknown kind is refused", []PruneKind{"snapshots"}, "", true},
		{"all combined with another kind is refused", []PruneKind{PruneAll, PruneImages}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PruneTarget(tt.kinds)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("PruneTarget(%v) = %q, want an error", tt.kinds, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("PruneTarget(%v) error = %v", tt.kinds, err)
			}
			if got != tt.want {
				t.Errorf("PruneTarget(%v) = %q, want %q", tt.kinds, got, tt.want)
			}
		})
	}
}

func TestSelfUpdateIsAValidCommandKind(t *testing.T) {
	if !SelfUpdate.Valid() {
		t.Error("SelfUpdate.Valid() = false, want true")
	}
	if CommandKind("not_a_kind").Valid() {
		t.Error("an unknown kind reported valid")
	}
}

// samePruneKinds reports whether a and b hold the same kinds in the same
// order.
func samePruneKinds(a, b []PruneKind) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestParsePruneTargetRoundTrips checks that ParsePruneTarget reads back
// the kinds PruneTarget was given -- expanded to every kind in PruneKinds
// when the target built was "all", since that is the whole point of
// storing "all" rather than the four kinds it stands for.
func TestParsePruneTargetRoundTrips(t *testing.T) {
	tests := []struct {
		name  string
		kinds []PruneKind
		want  []PruneKind // defaults to kinds when nil
	}{
		{name: "all", kinds: []PruneKind{PruneAll}, want: PruneKinds},
		{name: "one kind", kinds: []PruneKind{PruneVolumes}},
		{name: "every specific kind", kinds: PruneKinds},
		{
			name:  "a subset, out of order",
			kinds: []PruneKind{PruneBuildCache, PruneImages},
			want:  []PruneKind{PruneImages, PruneBuildCache}, // PruneTarget's own canonical order
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, err := PruneTarget(tt.kinds)
			if err != nil {
				t.Fatalf("PruneTarget(%v) error = %v", tt.kinds, err)
			}
			got, ok := ParsePruneTarget(target)
			if !ok {
				t.Fatalf("ParsePruneTarget(%q) ok = false, want true", target)
			}
			want := tt.want
			if want == nil {
				want = tt.kinds
			}
			if !samePruneKinds(got, want) {
				t.Errorf("ParsePruneTarget(%q) = %v, want %v", target, got, want)
			}
		})
	}
}

func TestParsePruneTargetRejectsGarbage(t *testing.T) {
	tests := []string{"", "bananas", "images:bananas", "all:images", "images:images"}
	for _, target := range tests {
		t.Run(target, func(t *testing.T) {
			if kinds, ok := ParsePruneTarget(target); ok {
				t.Errorf("ParsePruneTarget(%q) = %v, ok = true, want ok = false", target, kinds)
			}
		})
	}
}

func TestCommandKindValid(t *testing.T) {
	tests := []struct {
		kind CommandKind
		want bool
	}{
		{RestartUnit, true},
		{UnitLogs, true},
		{RestartContainer, true},
		{StartUnit, true},
		{StopUnit, true},
		{EnableUnit, true},
		{DisableUnit, true},
		{StartContainer, true},
		{StopContainer, true},
		{StartStack, true},
		{StopStack, true},
		{RestartStack, true},
		{ContainerLogs, true},
		{DockerPrune, true},
		{ConfigureProxy, true},
		{ConfigureEngines, true},
		{SelfUpdate, true},
		{"run_command", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := tt.kind.Valid(); got != tt.want {
			t.Errorf("CommandKind(%q).Valid() = %v, want %v", tt.kind, got, tt.want)
		}
	}
}

func TestPruneKindValid(t *testing.T) {
	tests := []struct {
		kind PruneKind
		want bool
	}{
		{PruneImages, true},
		{PruneContainers, true},
		{PruneVolumes, true},
		{PruneBuildCache, true},
		{PruneAll, true},
		{"snapshots", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := tt.kind.Valid(); got != tt.want {
			t.Errorf("PruneKind(%q).Valid() = %v, want %v", tt.kind, got, tt.want)
		}
	}
}

// A repository url reaches git as an argument and is written into both the
// build log and the checkout's .git/config, so what may hide a secret in it
// is refused before any of that.
func TestValidRepositoryURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"https", "https://github.com/acme/shop.git", true},
		{"ssh with the usual username", "ssh://git@github.com/acme/shop.git", true},
		{"the scp-like form every forge prints", "git@github.com:acme/shop.git", true},
		{"a repository on the host itself", "file:///srv/shop.git", true},

		{"a password in an https url", "https://user:token@github.com/acme/shop.git", false},
		{"a token as the https username", "https://ghp_secret@github.com/acme/shop.git", false},
		{"a password on an ssh url", "ssh://git:password@github.com/acme/shop.git", false},

		{"plain http", "http://github.com/acme/shop.git", false},
		{"the git protocol", "git://github.com/acme/shop.git", false},
		{"a bare path", "/srv/shop.git", false},
		{"something that reads as a flag", "--upload-pack=touch /tmp/x", false},
		{"a scheme and nothing after it", "https://", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidRepositoryURL(tt.url); got != tt.want {
				t.Errorf("ValidRepositoryURL(%q) = %v, want %v", tt.url, got, tt.want)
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

// A push webhook trusts GitHubRepository to say which applications a push is
// about, and a GitHub App source trusts it to say which repository a minted
// token is handed to: an application whose url names another forge must
// never be read as the "owner/repo" of some unrelated GitHub repository that
// happens to share the path.
func TestGitHubRepository(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
		ok   bool
	}{
		{"https", "https://github.com/acme/shop.git", "acme/shop", true},
		{"ssh with the usual username", "ssh://git@github.com/acme/shop.git", "acme/shop", true},
		{"the scp-like form every forge prints", "git@github.com:acme/shop.git", "acme/shop", true},
		{"https with no .git suffix", "https://github.com/acme/shop", "acme/shop", true},
		{"the host cased differently", "https://GitHub.com/acme/shop.git", "acme/shop", true},
		{"an https port", "https://github.com:443/acme/shop.git", "acme/shop", true},

		{"another forge over https", "https://gitlab.com/acme/shop.git", "", false},
		{"another forge over ssh", "ssh://git@bitbucket.org/acme/shop.git", "", false},
		{"another forge, scp-like", "git@gitlab.com:acme/shop.git", "", false},
		{"a host that only contains github.com", "https://github.com.evil.example/acme/shop.git", "", false},
		{"a local repository", "file:///srv/shop.git", "", false},
		{"a bare path", "/srv/shop.git", "", false},
		{"empty", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := GitHubRepository(tt.url)
			if got != tt.want || ok != tt.ok {
				t.Errorf("GitHubRepository(%q) = (%q, %v), want (%q, %v)", tt.url, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// A base directory or a watch path is compared against the paths a push
// payload names -- Application.Touches's underPrefix -- and GitHub's own
// paths never carry a leading "./", a doubled "/" or a trailing one. A form
// that only looks equivalent must be refused rather than accepted and
// silently never matched.
func TestValidRepositoryPath(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"a file", "compose.yml", true},
		{"a directory", "services/storefront", true},
		{"a deeper path", "deploy/compose/production.yml", true},

		{"a leading ./", "./services/storefront", false},
		{"a doubled slash", "services//storefront", false},
		{"a trailing slash", "services/storefront/", false},
		{"just a dot", ".", false},
		{"a dot segment in the middle", "services/./storefront", false},
		{"a trailing dot segment", "services/storefront/.", false},
		{"climbs out", "../etc/passwd", false},
		{"absolute", "/etc/passwd", false},
		{"reads as a flag", "-rf", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidRepositoryPath(tt.path); got != tt.want {
				t.Errorf("ValidRepositoryPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

// PublicDomain is what decides whether a route is served over TLS at all:
// asking a certificate authority for a name it can never issue for would fail
// on every renewal rather than once.
func TestPublicDomain(t *testing.T) {
	tests := []struct {
		name string
		s    string
		want bool
	}{
		{"an ordinary public name", "app.example.com", true},
		{"no dot at all", "localhost", false},
		{".local", "printer.local", false},
		{".internal", "db.internal", false},
		{".orb.local", "box.orb.local", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PublicDomain(tt.s); got != tt.want {
				t.Errorf("PublicDomain(%q) = %v, want %v", tt.s, got, tt.want)
			}
		})
	}
}

func TestComposeProject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		project     string
		environment string
		service     string
		id          string
		want        string
		wantErr     bool
	}{
		{
			name: "an application", project: "shop", environment: "production", service: "api", id: "0a1b2c3d",
			want: "shop-production-api-0a1b2c3d",
		},
		{
			name: "a database", project: "shop", environment: "production", service: "db", id: "0a1b2c3d",
			want: "shop-production-db-0a1b2c3d",
		},
		{
			name: "a bad application id", project: "shop", environment: "production", service: "db",
			id: "not-an-id", wantErr: true,
		},
		{
			name: "upper case", project: "Shop", environment: "production", service: "db", id: "0a1b2c3d",
			wantErr: true,
		},
		{
			name: "a space", project: "the shop", environment: "production", service: "db", id: "0a1b2c3d",
			wantErr: true,
		},
		{
			name:    "too long together",
			project: strings.Repeat("a", 40), environment: strings.Repeat("b", 40), service: "db", id: "0a1b2c3d",
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ComposeProject(tc.project, tc.environment, tc.service, tc.id)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ComposeProject = %q, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ComposeProject: %v", err)
			}
			if got != tc.want {
				t.Errorf("ComposeProject = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAllCommandKindsIsComplete parses model.go and counts the CommandKind
// constants it declares, so a kind added without joining AllCommandKinds (and
// so without Valid and the monitor-only walk) fails here.
func TestAllCommandKindsIsComplete(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "model.go", nil, 0)
	if err != nil {
		t.Fatalf("parse model.go: %v", err)
	}
	declared := map[string]bool{}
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
					declared[strings.Trim(lit.Value, `"`)] = true
				}
			}
		}
	}
	if len(declared) != len(AllCommandKinds) {
		t.Fatalf("model.go declares %d CommandKind constants, AllCommandKinds lists %d",
			len(declared), len(AllCommandKinds))
	}
	for _, k := range AllCommandKinds {
		if !declared[string(k)] {
			t.Errorf("AllCommandKinds lists %q, which model.go does not declare", k)
		}
		if !k.Valid() {
			t.Errorf("%q is in AllCommandKinds but not Valid", k)
		}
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

func TestCommandKindReadOnly(t *testing.T) {
	reads := []CommandKind{UnitLogs, ContainerLogs, StreamUnitLogs, StreamContainerLogs}
	for _, kind := range append(slices.Clone(AllCommandKinds), "", "made_up") {
		if got, want := kind.ReadOnly(), slices.Contains(reads, kind); got != want {
			t.Errorf("%q.ReadOnly() = %v, want %v", kind, got, want)
		}
	}
}
