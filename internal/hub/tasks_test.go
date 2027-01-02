package hub

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/blagojsk/machinator/internal/model"
)

// taskFixture is a fixture with one project, one environment and one
// application on the hosts it is given, which is the least a task needs to
// exist and to run.
type taskFixture struct {
	*fixture
	app model.Application
}

// newTaskFixture builds a fixture of its own, for the cases with no host in
// them at all.
func newTaskFixture(t *testing.T) *taskFixture {
	t.Helper()
	return newTaskFixtureOn(t, newFixture(t))
}

// newTaskFixtureOn adds the project, environment and application to a
// fixture the caller already has hosts from.
func newTaskFixtureOn(t *testing.T, f *fixture, hosts ...model.Host) *taskFixture {
	t.Helper()
	ctx := context.Background()
	project, err := f.org.AddProject(ctx, "acme", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.org.EnvironmentByName(ctx, project.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName: %v", err)
	}
	ids := make([]string, 0, len(hosts))
	for _, h := range hosts {
		ids = append(ids, h.ID)
	}
	app, err := f.org.AddApplication(ctx, model.Application{
		ProjectID:     project.ID,
		EnvironmentID: env.ID,
		Name:          "web",
		Kind:          model.KindCompose,
		Source:        model.Source{"url": "https://example.com/acme/web.git", "ref": "main"},
		Hosts:         ids,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return &taskFixture{fixture: f, app: app}
}

// addTask stores one task on the fixture's application.
func (f *taskFixture) addTask(t *testing.T, name, schedule string, argv ...string) model.ApplicationTask {
	t.Helper()
	task, err := f.org.AddApplicationTask(context.Background(), model.ApplicationTask{
		ApplicationID: f.app.ID,
		Name:          name,
		Service:       "api",
		Argv:          argv,
		Schedule:      schedule,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask(%q): %v", name, err)
	}
	f.events.take()
	return task
}

func TestApplicationTaskRefusesAnotherApplicationsTask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tf := newTaskFixtureOn(t, f)
	task := tf.addTask(t, "migrate", "every 15m", "ls")

	other, err := f.org.AddApplication(ctx, model.Application{
		ProjectID:     tf.app.ProjectID,
		EnvironmentID: tf.app.EnvironmentID,
		Name:          "worker",
		Kind:          model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if _, err := tf.ApplicationTask(ctx, tf.principal(""), other, task.ID); err == nil {
		t.Fatal("ApplicationTask found another application's task, want not found")
	}
}

const outputSentinel = "SENTINEL-s3cr3t-value"

func TestTrimOutput(t *testing.T) {
	long := strings.Repeat("é", maxTaskOutput) // two bytes a rune: a byte cut lands inside one
	tests := []struct {
		name, in string
		check    func(string) bool
	}{
		{"empty", "  \n", func(o string) bool { return o == "" }},
		{"trimmed", " ok\n", func(o string) bool { return o == "ok" }},
		{"nul dropped", "a\x00b", func(o string) bool { return o == "ab" }},
		{"invalid utf8 replaced", "a\xffb", func(o string) bool { return o == "a\ufffdb" }},
		{"cut on a rune with a mark", long, func(o string) bool {
			return utf8.ValidString(o) && strings.HasSuffix(o, "… (truncated)") && len(o) <= maxTaskOutput+len("… (truncated)")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trimOutput(tc.in); !tc.check(got) {
				t.Errorf("trimOutput = %q", got)
			}
		})
	}
}

func TestRunbookStepKeepsOnlyTheOutcomeOfApplicationSteps(t *testing.T) {
	s := &Service{}
	tests := []struct {
		kind model.RunbookStepKind
		ok   bool
		want string
	}{
		{model.StepDeployApplication, true, "succeeded"},
		{model.StepRollbackApplication, false, "failed"},
		{model.StepRunApplicationTask, true, "task succeeded"},
		{model.StepRunApplicationTask, false, "task failed"},
	}
	for _, tc := range tests {
		t.Run(string(tc.kind), func(t *testing.T) {
			res := model.CommandResult{OK: tc.ok, Output: outputSentinel, Error: outputSentinel}
			if got := s.stepResultOutput(model.RunbookStep{Kind: tc.kind}, res); got != tc.want {
				t.Errorf("kept %q, want %q", got, tc.want)
			}
		})
	}
}
