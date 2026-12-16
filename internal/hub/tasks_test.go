package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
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
	task, err := f.AddApplicationTask(context.Background(), f.principal("claude"), f.app, model.ApplicationTask{
		Name:     name,
		Service:  "api",
		Argv:     argv,
		Schedule: schedule,
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask(%q): %v", name, err)
	}
	f.events.take()
	return task
}

func TestAddApplicationTaskRecordsTheArgv(t *testing.T) {
	f := newTaskFixture(t)
	ctx := context.Background()

	task, err := f.AddApplicationTask(ctx, f.principal("claude"), f.app, model.ApplicationTask{
		Name: "migrate", Service: "api", Argv: []string{"rails", "db:migrate"},
		Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	if task.ApplicationID != f.app.ID {
		t.Errorf("application = %q, want the one it was added to", task.ApplicationID)
	}

	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Actor != "claude" {
		t.Fatalf("emitted %+v, want one action event by claude", events)
	}
	// What a task may run is the thing worth writing down, and it is written
	// down when the task is defined rather than when it runs.
	if !strings.Contains(events[0].Message, `["rails" "db:migrate"]`) {
		t.Errorf("event message = %q, want the argv in it", events[0].Message)
	}
	if !strings.Contains(events[0].Message, "every 15m") {
		t.Errorf("event message = %q, want the schedule in it", events[0].Message)
	}
}

func TestAddApplicationTaskRefusesWhatCannotRun(t *testing.T) {
	f := newTaskFixture(t)
	ctx := context.Background()
	tests := []struct {
		name string
		task model.ApplicationTask
	}{
		{"no argv", model.ApplicationTask{Name: "a", Schedule: "every 5m"}},
		{"a program that reads as a flag", model.ApplicationTask{Name: "a", Argv: []string{"-rf"}, Schedule: "every 5m"}},
		{"a schedule nothing parses", model.ApplicationTask{Name: "a", Argv: []string{"ls"}, Schedule: "hourly"}},
		{"an interval under a minute", model.ApplicationTask{Name: "a", Argv: []string{"ls"}, Schedule: "every 0m"}},
		{"a service name that is not one", model.ApplicationTask{
			Name: "a", Service: "-api", Argv: []string{"ls"}, Schedule: "every 5m"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.AddApplicationTask(ctx, f.principal("claude"), f.app, tt.task)
			if !errors.Is(err, model.ErrInvalidTask) {
				t.Fatalf("error = %v, want ErrInvalidTask", err)
			}
		})
	}
}

func TestRunApplicationTaskSendsTheStoredArgv(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	tf := newTaskFixtureOn(t, f, host)
	ctx := context.Background()
	task := tf.addTask(t, "migrate", "every 15m", "rails", "db:migrate")

	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "12 rows\n"}
	})

	res, err := tf.RunApplicationTask(ctx, f.principal("claude"), tf.app, task)
	if err != nil {
		t.Fatalf("RunApplicationTask: %v", err)
	}
	if !res.OK || res.Output != "12 rows\n" {
		t.Errorf("result = %+v, want the agent's answer", res)
	}
	if ran.Kind != model.RunApplicationTask || ran.Target != task.ID {
		t.Fatalf("the agent was handed %+v, want a run_application_task targeting the task id", ran)
	}
	if ran.Task == nil {
		t.Fatal("the command carried no task spec")
	}
	if got := strings.Join(ran.Task.Argv, " "); got != "rails db:migrate" {
		t.Errorf("argv = %q, want the stored one", got)
	}
	if ran.Task.Service != "api" || ran.Task.ApplicationID != tf.app.ID {
		t.Errorf("spec = %+v, want the application's own service and id", ran.Task)
	}
	if ran.Task.Project != "acme" || ran.Task.Environment != "production" {
		t.Errorf("spec = %+v, want the names its compose project is keyed by", ran.Task)
	}

	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventTaskSucceeded || events[0].Actor != "claude" {
		t.Fatalf("emitted %+v, want one task_succeeded event by claude", events)
	}
	if events[0].Message != "task migrate of web on web-1 succeeded" {
		t.Errorf("event message = %q, want the outcome and the host only", events[0].Message)
	}

	stored, err := f.org.ApplicationTaskByID(ctx, task.ID)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if stored.LastStatus != model.TaskSucceeded || stored.LastOutput != "12 rows" {
		t.Errorf("stored status %q output %q, want succeeded and the trimmed output", stored.LastStatus, stored.LastOutput)
	}
}

func TestRunApplicationTaskRecordsAFailure(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	tf := newTaskFixtureOn(t, f, host)
	ctx := context.Background()
	task := tf.addTask(t, "migrate", "every 15m", "rails", "db:migrate")

	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: false, Error: "service api is not running"}
	})

	if _, err := tf.RunApplicationTask(ctx, f.principal(""), tf.app, task); err != nil {
		t.Fatalf("RunApplicationTask: %v", err)
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventTaskFailed || events[0].Severity != model.Warning {
		t.Fatalf("emitted %+v, want one warning task_failed event", events)
	}
	stored, err := f.org.ApplicationTaskByID(ctx, task.ID)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if stored.LastStatus != model.TaskFailed {
		t.Errorf("last status = %q, want failed", stored.LastStatus)
	}
}

func TestRunApplicationTaskWithoutAHostToRunOn(t *testing.T) {
	ctx := context.Background()

	t.Run("an application on no hosts", func(t *testing.T) {
		tf := newTaskFixture(t)
		task := tf.addTask(t, "migrate", "every 15m", "ls")
		_, err := tf.RunApplicationTask(ctx, tf.principal("claude"), tf.app, task)
		if !errors.Is(err, ErrNoHosts) {
			t.Fatalf("error = %v, want ErrNoHosts", err)
		}
	})

	t.Run("an application whose hosts are all silent", func(t *testing.T) {
		f := newFixture(t)
		offline := f.addHost(t, "web-offline") // never reported
		tf := newTaskFixtureOn(t, f, offline)
		task := tf.addTask(t, "migrate", "every 15m", "ls")
		_, err := tf.RunApplicationTask(ctx, tf.principal("claude"), tf.app, task)
		if !errors.Is(err, ErrNoOnlineHost) {
			t.Fatalf("error = %v, want ErrNoOnlineHost", err)
		}
	})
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

func TestRunDueTasks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")
	tf := newTaskFixtureOn(t, f, host)

	due := tf.addTask(t, "due", "every 15m", "ls", "/")
	notDue := tf.addTask(t, "not-due", "every 2h", "ls", "/")

	ran := make(chan model.Command, 4)
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran <- cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "bin etc\n"}
	})

	// Nothing is due yet: a task waits a whole interval after it is added,
	// so writing one down never fires it at once.
	f.runDueTasks(ctx)
	select {
	case cmd := <-ran:
		t.Fatalf("a task ran before its first interval elapsed: %+v", cmd)
	case <-time.After(100 * time.Millisecond):
	}

	f.clock.advance(20 * time.Minute)
	f.runDueTasks(ctx)

	select {
	case cmd := <-ran:
		if cmd.Target != due.ID {
			t.Fatalf("ran %q, want the task that was due", cmd.Target)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the due task never reached the host")
	}
	select {
	case cmd := <-ran:
		t.Fatalf("a second task ran: %+v", cmd)
	case <-time.After(200 * time.Millisecond):
	}

	// The claim is what keeps the next sweep from starting it again while
	// it is still the same interval.
	f.runDueTasks(ctx)
	select {
	case cmd := <-ran:
		t.Fatalf("the sweep ran a claimed task again: %+v", cmd)
	case <-time.After(200 * time.Millisecond):
	}

	waitForStatus(t, tf, due.ID, model.TaskSucceeded)
	stored, err := f.org.ApplicationTaskByID(ctx, notDue.ID)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if !stored.LastRunAt.IsZero() {
		t.Errorf("a task that was not due has last_run_at %v", stored.LastRunAt)
	}
}

func TestRunDueTasksSkipsDisabledAndSilentHosts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	offline := f.addHost(t, "web-offline")
	tf := newTaskFixtureOn(t, f, offline)

	disabled, err := f.org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: tf.app.ID, Name: "disabled", Argv: []string{"ls"}, Schedule: "every 15m", Enabled: false,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	enabled := tf.addTask(t, "enabled", "every 15m", "ls")

	f.clock.advance(time.Hour)
	f.runDueTasks(ctx)

	// The enabled task is claimed -- the sweep does not know a host is
	// silent until it tries -- but nothing runs and no event is recorded.
	stored, err := f.org.ApplicationTaskByID(ctx, disabled.ID)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if !stored.LastRunAt.IsZero() {
		t.Errorf("a disabled task was claimed: last_run_at %v", stored.LastRunAt)
	}
	if _, err := f.org.ApplicationTaskByID(ctx, enabled.ID); err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	// A run that never happened is not an event: nothing ran on any host.
	time.Sleep(300 * time.Millisecond)
	if kinds := f.events.takeKinds(); len(kinds) > 0 {
		t.Fatalf("emitted %v for a task that never ran", kinds)
	}
}

// waitForStatus polls a task's stored status: a scheduled run happens on a
// goroutine of its own, so the row is written after runDueTasks returns.
func waitForStatus(t *testing.T, f *taskFixture, id string, want model.TaskStatus) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stored, err := f.org.ApplicationTaskByID(context.Background(), id)
		if err != nil {
			t.Fatalf("ApplicationTaskByID: %v", err)
		}
		if stored.LastStatus == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("task %s never reached status %q", id, want)
}

const outputSentinel = "SENTINEL-s3cr3t-value"

func TestTaskOutputStaysOutOfEvents(t *testing.T) {
	tests := []struct {
		name string
		res  model.CommandResult
		say  string
	}{
		{"succeeded", model.CommandResult{OK: true, Output: "token=" + outputSentinel}, "task migrate of web on web-1 succeeded"},
		{"failed", model.CommandResult{OK: false, Error: "boom " + outputSentinel, Output: outputSentinel},
			"task migrate of web on web-1 failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.online(t, "web-1")
			tf := newTaskFixtureOn(t, f, host)
			task := tf.addTask(t, "migrate", "every 15m", "rails", "db:migrate")
			fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
				res := tc.res
				res.ID = cmd.ID
				return res
			})
			if _, err := tf.RunApplicationTask(context.Background(), f.principal("claude"), tf.app, task); err != nil {
				t.Fatal(err)
			}
			for _, e := range f.events.take() {
				if strings.Contains(e.Message, outputSentinel) || e.Message != tc.say {
					t.Errorf("event message = %q, want %q", e.Message, tc.say)
				}
			}
			stored, err := f.org.ApplicationTaskByID(context.Background(), task.ID)
			if err != nil || !strings.Contains(stored.LastOutput, outputSentinel) {
				t.Errorf("last_output = %q, %v; want the sentinel kept there", stored.LastOutput, err)
			}
		})
	}
}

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
