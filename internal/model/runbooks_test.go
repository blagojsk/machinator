package model_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

func TestRunbookValidateRefusesWhatCannotRun(t *testing.T) {
	restart := model.RunbookStep{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service"}
	tests := []struct {
		name    string
		runbook model.Runbook
		want    string
	}{
		{"no name", model.Runbook{Steps: []model.RunbookStep{restart}}, "needs a name"},
		{"a name that is not one", model.Runbook{
			Name: "-rf", Steps: []model.RunbookStep{restart}}, "is not a runbook name"},
		{"no steps", model.Runbook{Name: "nightly"}, "at least one step"},
		{"a kind outside the vocabulary", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: "run_command", Host: "web-1"}}}, "is not a step kind"},
		{"a restart with no unit", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRestartUnit, Host: "web-1"}}}, "needs a unit"},
		{"a restart with no host", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRestartUnit, Unit: "nginx.service"}}}, "needs a host"},
		{"a unit name that is not one", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRestartUnit, Host: "web-1", Unit: "--force"}}}, "is not a unit name"},
		{"a container name that is not one", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRestartContainer, Host: "web-1", Container: "; rm -rf /"}}}, "is not a container name"},
		{"an unknown kind lists all thirteen", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: "run_command", Host: "web-1"}}},
			"restart_unit, start_unit, stop_unit, enable_unit, disable_unit, restart_container, start_container, " +
				"stop_container, run_cleanup, deploy_application, rollback_application, run_application_task, " +
				"update_agent"},
		{"a cleanup with no kinds", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRunCleanup, Host: "web-1"}}}, "at least one kind"},
		{"a cleanup kind that is not one", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRunCleanup, Host: "web-1", Kinds: []model.PruneKind{"everything"}}}}, "is not a cleanup kind"},
		{"a deploy with no application", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepDeployApplication}}}, "needs an application"},
		{"a task step with no task", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepRunApplicationTask, Application: "a1b2c3d4"}}}, "needs a task"},
		{"an update with no version", model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
			{Kind: model.StepUpdateAgent, Host: "web-1"}}}, "is not a version"},
	}
	for _, kind := range []model.RunbookStepKind{
		model.StepStartUnit, model.StepStopUnit, model.StepEnableUnit, model.StepDisableUnit,
		model.StepStartContainer, model.StepStopContainer,
	} {
		name, field := "unit", model.RunbookStep{Kind: kind, Host: "web-1"}
		if kind == model.StepStartContainer || kind == model.StepStopContainer {
			name = "container"
		}
		set := func(step model.RunbookStep, v string) model.RunbookStep {
			if name == "unit" {
				step.Unit = v
			} else {
				step.Container = v
			}
			return step
		}
		rb := func(step model.RunbookStep) model.Runbook {
			return model.Runbook{Name: "nightly", Steps: []model.RunbookStep{step}}
		}
		tests = append(tests, []struct {
			name    string
			runbook model.Runbook
			want    string
		}{
			{string(kind) + " with no host", rb(set(model.RunbookStep{Kind: kind}, "x")), "needs a host"},
			{string(kind) + " with no " + name, rb(field), "needs a " + name},
			{string(kind) + " with a bad name", rb(set(field, "--force")), "is not a " + name + " name"},
		}...)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.runbook.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want a refusal")
			}
			if !errors.Is(err, model.ErrInvalidRunbook) {
				t.Errorf("Validate() = %v, want it to wrap ErrInvalidRunbook", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Validate() = %q, want it to say %q", err, tt.want)
			}
		})
	}
}

func TestRunbookValidateAcceptsEveryKindInTheVocabulary(t *testing.T) {
	runbook := model.Runbook{Name: "nightly", Steps: []model.RunbookStep{
		{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service"},
		{Kind: model.StepStartUnit, Host: "web-1", Unit: "nginx.service"},
		{Kind: model.StepStopUnit, Host: "web-1", Unit: "nginx.service"},
		{Kind: model.StepEnableUnit, Host: "web-1", Unit: "nginx.service"},
		{Kind: model.StepDisableUnit, Host: "web-1", Unit: "nginx.service"},
		{Kind: model.StepRestartContainer, Host: "web-1", Container: "api"},
		{Kind: model.StepStartContainer, Host: "web-1", Container: "api"},
		{Kind: model.StepStopContainer, Host: "web-1", Container: "api"},
		{Kind: model.StepRunCleanup, Host: "web-1", Kinds: []model.PruneKind{model.PruneImages}},
		{Kind: model.StepDeployApplication, Application: "a1b2c3d4"},
		{Kind: model.StepRollbackApplication, Application: "a1b2c3d4", To: "d4c3b2a1"},
		{Kind: model.StepRunApplicationTask, Application: "a1b2c3d4", Task: "migrate"},
		{Kind: model.StepUpdateAgent, Host: "web-1", Version: "v0.4.0"},
	}}
	if len(runbook.Steps) != len(model.RunbookStepKinds) {
		t.Fatalf("the table has %d steps and there are %d kinds: one of them is untested",
			len(runbook.Steps), len(model.RunbookStepKinds))
	}
	if err := runbook.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

// A step that says nothing about approval asks for it: the default has to
// survive JSON, where a missing bool is false.
func TestRunbookStepDefaultsToNeedingApproval(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{"the key is absent", `{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service"}`, true},
		{"it says false", `{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service",
			"needs_approval": false}`, false},
		{"it says true", `{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service",
			"needs_approval": true}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var step model.RunbookStep
			if err := json.Unmarshal([]byte(tt.body), &step); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if step.NeedsApproval != tt.want {
				t.Errorf("NeedsApproval = %t, want %t", step.NeedsApproval, tt.want)
			}
			// The key is always written back, so what is stored says which
			// it is rather than leaving the next reader to the default.
			encoded, err := json.Marshal(step)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if !strings.Contains(string(encoded), `"needs_approval"`) {
				t.Errorf("encoded = %s, want needs_approval in it", encoded)
			}
		})
	}
}

func TestRunbookNeedsApproval(t *testing.T) {
	free := model.RunbookStep{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service"}
	gated := free
	gated.NeedsApproval = true
	tests := []struct {
		name  string
		steps []model.RunbookStep
		want  bool
	}{
		{"no step asks", []model.RunbookStep{free, free}, false},
		{"one step asks", []model.RunbookStep{free, gated}, true},
		{"every step asks", []model.RunbookStep{gated, gated}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (model.Runbook{Steps: tt.steps}).NeedsApproval(); got != tt.want {
				t.Errorf("NeedsApproval() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestRunbookStepDescribeNamesWhatItActsOn(t *testing.T) {
	tests := []struct {
		step model.RunbookStep
		want string
	}{
		{model.RunbookStep{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service"},
			"restart_unit nginx.service on web-1"},
		{model.RunbookStep{Kind: model.StepStopUnit, Host: "web-1", Unit: "nginx.service"},
			"stop_unit nginx.service on web-1"},
		{model.RunbookStep{Kind: model.StepDisableUnit, Host: "web-1", Unit: "nginx.service"},
			"disable_unit nginx.service on web-1"},
		{model.RunbookStep{Kind: model.StepStopContainer, Host: "web-1", Container: "api"},
			"stop_container api on web-1"},
		{model.RunbookStep{Kind: model.StepRunCleanup, Host: "web-1",
			Kinds: []model.PruneKind{model.PruneImages, model.PruneVolumes}}, "run_cleanup images,volumes on web-1"},
		{model.RunbookStep{Kind: model.StepRollbackApplication, Application: "a1", To: "d4"},
			"rollback_application a1 to d4"},
		{model.RunbookStep{Kind: model.StepUpdateAgent, Host: "web-1", Version: "v0.4.0"},
			"update_agent web-1 to v0.4.0"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.step.Describe(); got != tt.want {
				t.Errorf("Describe() = %q, want %q", got, tt.want)
			}
		})
	}
}
