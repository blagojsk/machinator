package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestExecute_RunApplicationTask checks the one command kind whose argv the
// agent never chooses: it comes off the spec the hub built from a stored
// task, and the agent hands it to the executor unchanged.
func TestExecute_RunApplicationTask(t *testing.T) {
	spec := &model.TaskSpec{
		TaskID:          "11223344",
		Name:            "migrate",
		ApplicationID:   "a1b2c3d4",
		ApplicationName: "storefront",
		Project:         "shop",
		Environment:     "production",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: "https://example.test/acme/shop.git", Ref: "main", Path: "compose.yml"},
		Service:         "api",
		Argv:            []string{"rails", "db:migrate"},
	}

	t.Run("a task that worked", func(t *testing.T) {
		d := &fakeDeploy{output: "12 rows\n"}
		c := Collectors{Host: fakeHost{}, Deploy: d}
		result := Execute(context.Background(), c,
			model.Command{ID: "cmd-1", Kind: model.RunApplicationTask, Target: spec.TaskID, Task: spec}, nil)

		if !result.OK {
			t.Fatalf("result = %+v, want ok", result)
		}
		if result.Output != "12 rows\n" {
			t.Errorf("output = %q, want the task's own", result.Output)
		}
		if len(d.tasks) != 1 {
			t.Fatalf("executor saw %d tasks, want one", len(d.tasks))
		}
		if got := strings.Join(d.tasks[0].Argv, " "); got != "rails db:migrate" {
			t.Errorf("argv = %q, want the one the command carried", got)
		}
		if d.tasks[0].Service != "api" {
			t.Errorf("service = %q, want the one the command carried", d.tasks[0].Service)
		}
		if len(d.deploys) != 0 || len(d.rollbacks) != 0 {
			t.Error("a task reached the deploy or rollback path")
		}
	})

	t.Run("a task that failed carries the reason", func(t *testing.T) {
		d := &fakeDeploy{output: "service api is not running\n", err: errors.New("docker compose exec: exit status 1")}
		c := Collectors{Host: fakeHost{}, Deploy: d}
		result := Execute(context.Background(), c,
			model.Command{ID: "cmd-1", Kind: model.RunApplicationTask, Target: spec.TaskID, Task: spec}, nil)

		if result.OK {
			t.Fatalf("result = %+v, want not ok", result)
		}
		if !strings.Contains(result.Error, "exit status 1") {
			t.Errorf("error = %q, want the executor's own", result.Error)
		}
	})

	t.Run("a command with no task in it", func(t *testing.T) {
		d := &fakeDeploy{}
		c := Collectors{Host: fakeHost{}, Deploy: d}
		result := Execute(context.Background(), c,
			model.Command{ID: "cmd-1", Kind: model.RunApplicationTask, Target: spec.TaskID}, nil)

		if result.OK || result.Error != "no task in the command" {
			t.Errorf("result = %+v, want a refusal naming the missing task", result)
		}
		if len(d.tasks) != 0 {
			t.Error("a command with no task still reached the executor")
		}
	})

	t.Run("a host with no deploy executor", func(t *testing.T) {
		result := Execute(context.Background(), Collectors{Host: fakeHost{}},
			model.Command{ID: "cmd-1", Kind: model.RunApplicationTask, Target: spec.TaskID, Task: spec}, nil)

		if result.OK || result.Error != "deploys not available" {
			t.Errorf("result = %+v, want a refusal saying deploys are unavailable", result)
		}
	})

	t.Run("a target that is not a task id", func(t *testing.T) {
		d := &fakeDeploy{}
		c := Collectors{Host: fakeHost{}, Deploy: d}
		result := Execute(context.Background(), c,
			model.Command{ID: "cmd-1", Kind: model.RunApplicationTask, Target: "../../etc", Task: spec}, nil)

		if result.OK || result.Error != "invalid target" {
			t.Errorf("result = %+v, want the target refused before anything ran", result)
		}
		if len(d.tasks) != 0 {
			t.Error("a refused target still reached the executor")
		}
	})
}
