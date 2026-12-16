package model_test

import (
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

func TestValidRegistryServer(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"registry.example.com", true},
		{"ghcr.io", true},
		{"localhost:5000", true},
		{"registry-1.docker.io", true},
		{"", false},
		// A scheme, a path or a credential would all end up somewhere a
		// server name is concatenated into an image reference.
		{"https://registry.example.com", false},
		{"registry.example.com/acme", false},
		{"user@registry.example.com", false},
		{"-registry.example.com", false},
		{"registry example.com", false},
	} {
		t.Run(tc.in, func(t *testing.T) {
			if got := model.ValidRegistryServer(tc.in); got != tc.want {
				t.Errorf("ValidRegistryServer(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestValidRegistryUsername(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"acme", true},
		{"acme-team", true},
		{"acme.team_1", true},
		{"", false},
		// A leading dash would be read as a flag by docker login, and a
		// slash would make the namespace two path segments.
		{"-oops", false},
		{"acme/team", false},
		{"acme team", false},
	} {
		t.Run(tc.in, func(t *testing.T) {
			if got := model.ValidRegistryUsername(tc.in); got != tc.want {
				t.Errorf("ValidRegistryUsername(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestRegistryCredentialValid(t *testing.T) {
	for _, tc := range []struct {
		name string
		cred model.RegistryCredential
		want bool
	}{
		{
			name: "whole",
			cred: model.RegistryCredential{Server: "ghcr.io", Username: "acme", Password: "token"},
			want: true,
		},
		{
			name: "no password",
			cred: model.RegistryCredential{Server: "ghcr.io", Username: "acme"},
		},
		{
			// A newline would end the one line docker login reads from stdin.
			name: "a password with a newline",
			cred: model.RegistryCredential{Server: "ghcr.io", Username: "acme", Password: "to\nken"},
		},
		{
			name: "a server with a scheme",
			cred: model.RegistryCredential{Server: "https://ghcr.io", Username: "acme", Password: "token"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cred.Valid(); got != tc.want {
				t.Errorf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidImageReference(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"nginx:alpine", true},
		{"registry.example.com/acme/web:1.4", true},
		{"registry.example.com:5000/acme/web@sha256:aa", true},
		{"paketobuildpacks/builder-jammy-base", true},
		{"", false},
		// A leading dash is a flag, a space is two arguments, and ".." is a
		// path climbing out of wherever it lands.
		{"--privileged", false},
		{"nginx alpine", false},
		{"acme/../web", false},
	} {
		t.Run(tc.in, func(t *testing.T) {
			if got := model.ValidImageReference(tc.in); got != tc.want {
				t.Errorf("ValidImageReference(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestImageRepositories(t *testing.T) {
	const want = "registry.example.com/acme/machinator-a1b2c3d4"
	if got := model.BuildImageRepository("registry.example.com", "acme", "a1b2c3d4"); got != want {
		t.Errorf("BuildImageRepository = %q, want %q", got, want)
	}
	if got := model.LocalImageRepository("a1b2c3d4"); got != "machinator/a1b2c3d4" {
		t.Errorf("LocalImageRepository = %q, want machinator/a1b2c3d4", got)
	}
	// Both are image references in their own right, since a tag is appended
	// to them and the whole thing reaches docker as one argument.
	if !model.ValidImageReference(want + ":0123456789abcdef0123456789abcdef01234567") {
		t.Error("a pushed reference is not a valid image reference")
	}
}

func TestApplicationKindBuiltAndClones(t *testing.T) {
	for _, tc := range []struct {
		kind   model.ApplicationKind
		valid  bool
		built  bool
		clones bool
	}{
		{model.KindCompose, true, false, true},
		{model.KindImage, true, false, false},
		{model.KindStatic, true, true, true},
		{model.KindDockerfile, true, true, true},
		{model.KindBuildpack, true, true, true},
		{model.ApplicationKind("helm"), false, false, false},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Valid(); got != tc.valid {
				t.Errorf("Valid() = %v, want %v", got, tc.valid)
			}
			if got := tc.kind.Built(); got != tc.built {
				t.Errorf("Built() = %v, want %v", got, tc.built)
			}
			if got := tc.kind.Clones(); got != tc.clones {
				t.Errorf("Clones() = %v, want %v", got, tc.clones)
			}
		})
	}
}

func TestDeploySourceOfReadsTheBuildKeys(t *testing.T) {
	source := model.Source{
		"kind": "dockerfile",
		"url":  "https://example.com/acme/web.git",
		// The four build keys are keys of the source object and have no
		// column of their own, so a build added later needs no migration.
		"dockerfile": "services/api/Dockerfile",
		"context":    "services/api",
		"build_dir":  "public",
		"builder":    "paketobuildpacks/builder-jammy-tiny",
	}
	got := model.DeploySourceOf(source)
	if got.Dockerfile != "services/api/Dockerfile" || got.Context != "services/api" ||
		got.BuildDir != "public" || got.Builder != "paketobuildpacks/builder-jammy-tiny" {
		t.Fatalf("DeploySourceOf = %+v, want the four build keys", got)
	}

	// The defaults are filled in here so no agent has to know them.
	bare := model.DeploySourceOf(model.Source{"url": "https://example.com/acme/web.git"})
	if bare.Dockerfile != model.DefaultDockerfile || bare.Builder != model.DefaultBuilder {
		t.Errorf("DeploySourceOf = %+v, want the dockerfile and builder defaults", bare)
	}
	if bare.Context != "" || bare.BuildDir != "" {
		t.Errorf("DeploySourceOf = %+v, want no context or build directory: both mean the base directory", bare)
	}
}
