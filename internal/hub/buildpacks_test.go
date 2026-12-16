package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// registryFor stores one registry credential on the fixture's organization.
func (f *deployFixture) registryFor(t *testing.T, name string) model.Registry {
	t.Helper()
	reg, err := f.CreateRegistry(context.Background(), f.actor, name, "registry.test", "acme", "hunter2-hunter2")
	if err != nil {
		t.Fatalf("CreateRegistry(%q): %v", name, err)
	}
	return reg
}

// builtApplication replaces the fixture's compose application with one of a
// built kind, optionally on a registry and a build host.
func (f *deployFixture) builtApplication(t *testing.T, kind model.ApplicationKind, registryID, buildHostID string) model.Application {
	t.Helper()
	app := f.app
	app.Kind = kind
	app.Source = model.Source{"kind": string(kind), "url": "https://example.test/acme/shop.git", "ref": "main"}
	app.RegistryID = registryID
	app.BuildHostID = buildHostID
	updated, err := f.UpdateApplication(context.Background(), f.actor, app)
	if err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	f.app = updated
	return updated
}

func TestDeployOfABuiltKindCarriesBuildArgsAndTheRegistry(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	// One of each: a run-time variable and a build-time one. Only the second
	// may reach the build, because a build argument ends up in an image layer.
	f.setVariable(t, "TOKEN", "s3cret", true)
	if _, err := f.SetVariable(ctx, f.actor, model.Variable{
		Scope: model.ApplicationScope, ScopeID: f.app.ID, Name: "VERSION", Value: "1.4", BuildTime: true,
	}); err != nil {
		t.Fatalf("SetVariable: %v", err)
	}
	reg := f.registryFor(t, "ghcr")
	f.builtApplication(t, model.KindDockerfile, reg.ID, "")

	agent := &deployAgent{commit: "abcdef1", images: map[string]string{"storefront": "machinator/x@sha256:aa"}}
	startDeployAgent(t, f, agent, f.host.ID)
	if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	f.settled(t, 1)

	commands := agent.commands()
	if len(commands) != 1 {
		t.Fatalf("the host got %d commands, want 1", len(commands))
	}
	cmd := commands[0]
	if cmd.Kind != model.DeployApplication {
		t.Errorf("kind = %q, want %q: a build on the target host is a step of a deploy", cmd.Kind, model.DeployApplication)
	}
	spec := cmd.Deploy
	if spec.Kind != model.KindDockerfile {
		t.Errorf("spec kind = %q, want %q", spec.Kind, model.KindDockerfile)
	}
	if spec.Variables["TOKEN"] != "s3cret" || spec.Variables["VERSION"] != "1.4" {
		t.Errorf("variables = %v, want both in clear", spec.Variables)
	}
	if spec.BuildArgs["VERSION"] != "1.4" {
		t.Errorf("build args = %v, want the build-time variable", spec.BuildArgs)
	}
	if _, ok := spec.BuildArgs["TOKEN"]; ok {
		t.Errorf("build args = %v, want no run-time variable in them", spec.BuildArgs)
	}
	if spec.Registry == nil || spec.Registry.Password != "hunter2-hunter2" {
		t.Fatalf("registry = %+v, want the credential in clear", spec.Registry)
	}
	if spec.Registry.Server != "registry.test" || spec.Registry.Username != "acme" {
		t.Errorf("registry = %+v, want the stored server and username", spec.Registry)
	}
	// Nothing is pushed by a build on the target host, so there is no
	// repository to name.
	if spec.ImageRepository != "" {
		t.Errorf("image repository = %q, want none: this host builds for itself", spec.ImageRepository)
	}
}

func TestApplicationRefusesAnImpossibleBuildHost(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	builder := f.online(t, "builder-1")
	reg := f.registryFor(t, "ghcr")

	for _, tc := range []struct {
		name       string
		registryID string
		buildHost  string
		want       error
	}{
		{
			name:      "a build host with nowhere to push",
			buildHost: builder.ID,
			want:      ErrBuildHostNeedsRegistry,
		},
		{
			name:       "a build host that also runs the application",
			registryID: reg.ID,
			buildHost:  f.host.ID,
			want:       ErrBuildHostIsTarget,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := f.app
			app.Kind = model.KindDockerfile
			app.RegistryID = tc.registryID
			app.BuildHostID = tc.buildHost
			_, err := f.UpdateApplication(ctx, f.actor, app)
			if !errors.Is(err, tc.want) {
				t.Fatalf("UpdateApplication error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestBuildHostBuildsAndThenTheTargetsDeployTheDigest(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	builder := f.online(t, "builder-1")
	reg := f.registryFor(t, "ghcr")
	app := f.builtApplication(t, model.KindDockerfile, reg.ID, builder.ID)

	repository := model.BuildImageRepository(reg.Server, reg.Username, app.ID)
	digest := repository + "@sha256:aa"
	agent := &deployAgent{
		commit: "0123456789abcdef0123456789abcdef01234567",
		images: map[string]string{app.Name: digest},
	}
	startDeployAgent(t, f, agent, builder.ID, f.host.ID)

	queued, err := f.Deploy(ctx, f.actor, app, "", "")
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	// The act queues the build alone: the hosts that run the application are
	// asked for nothing until there is an image for them to run.
	if len(queued) != 1 || queued[0].HostID != builder.ID {
		t.Fatalf("Deploy returned %+v, want one row on the build host", queued)
	}
	// Two acts, two numbers: a build and a deploy are two jobs on two
	// machines, each with its own log and its own outcome.
	rows := f.settled(t, 2)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want one for the build and one for the deploy", rows)
	}
	byHost := make(map[string]model.Deployment, len(rows))
	for _, d := range rows {
		byHost[d.HostID] = d
		if d.Status != model.DeploymentSucceeded {
			t.Fatalf("deployment on %s = %q, log %q", d.HostID, d.Status, d.Log)
		}
	}
	if byHost[builder.ID].Number == byHost[f.host.ID].Number {
		t.Errorf("the build and the deploy share number %d, want one each", byHost[builder.ID].Number)
	}

	var build, deploy model.Command
	for _, cmd := range agent.commands() {
		switch cmd.Kind {
		case model.BuildApplication:
			build = cmd
		case model.DeployApplication:
			deploy = cmd
		}
	}
	if build.Deploy == nil {
		t.Fatal("the build host got no build_application command")
	}
	if build.Deploy.ImageRepository != repository {
		t.Errorf("image repository = %q, want %q", build.Deploy.ImageRepository, repository)
	}
	if build.Deploy.Kind != model.KindDockerfile {
		t.Errorf("the build's kind = %q, want the application's", build.Deploy.Kind)
	}
	if build.Deploy.Registry == nil {
		t.Error("the build carries no registry to push to")
	}
	if deploy.Deploy == nil {
		t.Fatal("the target host got no deploy_application command")
	}
	// The target runs a plain image, at the digest the build recorded: it
	// clones nothing and builds nothing.
	if deploy.Deploy.Kind != model.KindImage {
		t.Errorf("the deploy's kind = %q, want %q", deploy.Deploy.Kind, model.KindImage)
	}
	if deploy.Deploy.Source.Image != digest {
		t.Errorf("the deploy names %q, want the pushed digest %q", deploy.Deploy.Source.Image, digest)
	}
	if deploy.Deploy.Source.URL != "" || deploy.Deploy.DeployKey != "" || deploy.Deploy.CloneURL != "" {
		t.Errorf("the deploy carries clone material it will not use: %+v", deploy.Deploy)
	}
	if deploy.Deploy.Registry == nil {
		t.Error("the deploy carries no registry to pull the private image with")
	}
}

func TestBuildThatFailsDeploysNothing(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	builder := f.online(t, "builder-1")
	reg := f.registryFor(t, "ghcr")
	app := f.builtApplication(t, model.KindDockerfile, reg.ID, builder.ID)

	agent := &deployAgent{fail: "docker build: exit status 1"}
	startDeployAgent(t, f, agent, builder.ID, f.host.ID)
	if _, err := f.Deploy(ctx, f.actor, app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	rows := f.settled(t, 1)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want only the build's", rows)
	}
	if rows[0].Status != model.DeploymentFailed {
		t.Errorf("the build is %q, want %q", rows[0].Status, model.DeploymentFailed)
	}
	for _, cmd := range agent.commands() {
		if cmd.Kind == model.DeployApplication {
			t.Fatal("a failed build still deployed")
		}
	}
}

func TestDeleteRegistryRefusedWhileAnApplicationUsesIt(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	reg := f.registryFor(t, "ghcr")
	f.builtApplication(t, model.KindDockerfile, reg.ID, "")

	err := f.DeleteRegistry(ctx, f.actor, reg.ID)
	if !errors.Is(err, ErrRegistryInUse) {
		t.Fatalf("DeleteRegistry error = %v, want %v", err, ErrRegistryInUse)
	}
	app := f.app
	app.RegistryID = ""
	if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if err := f.DeleteRegistry(ctx, f.actor, reg.ID); err != nil {
		t.Fatalf("DeleteRegistry: %v", err)
	}
}
