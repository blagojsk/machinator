package hub

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

func TestSetApplicationSettings(t *testing.T) {
	tf := newTaskFixture(t)
	ctx := context.Background()

	settings := model.RuntimeSettings{Services: map[string]model.ServiceSettings{
		"web": {Restart: model.RestartUnlessStop, Memory: 512 << 20, Ports: []string{"8080:80"}},
	}}
	updated, err := tf.SetApplicationSettings(ctx, tf.principal("claude"), tf.app, settings)
	if err != nil {
		t.Fatalf("SetApplicationSettings: %v", err)
	}
	if updated.Settings.Services["web"].Memory != 512<<20 {
		t.Errorf("settings = %+v, want the memory limit stored", updated.Settings)
	}

	events := tf.events.take()
	if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Actor != "claude" {
		t.Fatalf("emitted %+v, want one action event by claude", events)
	}
	if !strings.Contains(events[0].Message, "web") {
		t.Errorf("event message = %q, want the service in it", events[0].Message)
	}

	// Nothing is deployed by a settings write: the override reaches a host
	// with the next deploy.
	read, err := tf.org.ApplicationByID(ctx, tf.app.ID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if read.Settings.Services["web"].Restart != model.RestartUnlessStop {
		t.Errorf("stored settings = %+v, want what was set", read.Settings)
	}
}

func TestSetApplicationSettingsRefusesWhatCannotBeRendered(t *testing.T) {
	tf := newTaskFixture(t)
	ctx := context.Background()
	tests := []struct {
		name     string
		settings model.RuntimeSettings
	}{
		{"a port that does not parse", model.RuntimeSettings{Services: map[string]model.ServiceSettings{
			"web": {Ports: []string{"nope"}}}}},
		{"a volume with a relative source", model.RuntimeSettings{Services: map[string]model.ServiceSettings{
			"web": {Volumes: []string{"./data:/var/lib/data"}}}}},
		{"a health check given as a shell string", model.RuntimeSettings{Services: map[string]model.ServiceSettings{
			"web": {Healthcheck: &model.Healthcheck{Test: []string{"CMD-SHELL", "curl -f localhost"}}}}}},
		{"an extra key the schema already writes", model.RuntimeSettings{Services: map[string]model.ServiceSettings{
			"web": {Extra: map[string]any{"ports": []any{"8080:80"}}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tf.SetApplicationSettings(ctx, tf.principal("claude"), tf.app, tt.settings)
			if !errors.Is(err, model.ErrInvalidSettings) {
				t.Fatalf("error = %v, want ErrInvalidSettings", err)
			}
			if kinds := tf.events.takeKinds(); len(kinds) != 0 {
				t.Errorf("emitted %v for a refused write", kinds)
			}
		})
	}
}

func TestDeployCarriesTheApplicationSettings(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	tf := newTaskFixtureOn(t, f, host)
	ctx := context.Background()

	settings := model.RuntimeSettings{Services: map[string]model.ServiceSettings{
		"web": {Restart: model.RestartAlways, CPUs: 0.5},
	}}
	if _, err := tf.SetApplicationSettings(ctx, tf.principal("claude"), tf.app, settings); err != nil {
		t.Fatalf("SetApplicationSettings: %v", err)
	}
	f.events.take()

	app, err := f.org.ApplicationByID(ctx, tf.app.ID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}

	specs := make(chan *model.DeploySpec, 2)
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		specs <- cmd.Deploy
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "up\n", Commit: "deadbeef"}
	})
	if _, err := tf.Deploy(ctx, tf.principal("claude"), app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	spec := <-specs
	if spec == nil {
		t.Fatal("the deploy command carried no spec")
	}
	if got := spec.Settings.Services["web"]; got.Restart != model.RestartAlways || got.CPUs != 0.5 {
		t.Errorf("spec settings = %+v, want the application's own", spec.Settings)
	}
}
