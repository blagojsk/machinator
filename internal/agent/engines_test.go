package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeEngines is agent.EnginesCollector: it records the spec it was configured with and answers with fixed samples.
type fakeEngines struct {
	mu      sync.Mutex
	spec    model.EnginesSpec
	configs int
	samples []model.EngineSample
}

func (f *fakeEngines) Configure(spec model.EnginesSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spec = spec
	f.configs++
}

func (f *fakeEngines) Collect(context.Context) []model.EngineSample { return f.samples }

func (f *fakeEngines) Revision() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spec.Revision
}

func TestExecute_ConfigureEngines(t *testing.T) {
	pg := model.EngineTargetSpec{ID: "11111111", Kind: model.EngineKindPostgreSQL, Name: "orders",
		Container: "machinator-db-0a1b2c3d", User: "orders"}
	pgURL := model.EngineTargetSpec{ID: "33333333", Kind: model.EngineKindPostgreSQL, Name: "ext",
		URL: "postgres://u:very-secret@db:5432/u?sslmode=disable"}
	ng := model.EngineTargetSpec{ID: "22222222", Kind: model.EngineKindNginx, Name: "web", URL: "http://127.0.0.1/nginx_status"}

	tests := []struct {
		name      string
		collector EnginesCollector
		spec      *model.EnginesSpec
		wantOK    bool
		wantError string
		wantCount int
	}{
		{"a configuration is applied", &fakeEngines{}, &model.EnginesSpec{Revision: "r1",
			Targets: []model.EngineTargetSpec{pg, pgURL, ng}}, true, "", 3},
		{"an empty configuration clears", &fakeEngines{}, &model.EnginesSpec{}, true, "", 0},
		{"a build with no engines refuses", nil, &model.EnginesSpec{}, false, "engines not available", 0},
		{"a command with no spec refuses", &fakeEngines{}, nil, false, "no engines in the command", 0},
		{"an unknown kind is invalid", &fakeEngines{}, &model.EnginesSpec{Targets: []model.EngineTargetSpec{
			{ID: "44444444", Kind: "mysql", Name: "x", URL: "mysql://x"}}}, false, "invalid target", 0},
		{"a bad name is invalid", &fakeEngines{}, &model.EnginesSpec{Targets: []model.EngineTargetSpec{
			{ID: "44444444", Kind: model.EngineKindNginx, Name: "a b; rm -rf", URL: "http://x/"}}}, false, "invalid target", 0},
		{"a managed database with a bad user is invalid", &fakeEngines{}, &model.EnginesSpec{
			Targets: []model.EngineTargetSpec{{ID: "44444444", Kind: model.EngineKindPostgreSQL, Name: "x",
				Container: "machinator-db-0a1b2c3d", User: "-c evil"}}}, false, "invalid target", 0},
		{"a postgresql target with neither way in is invalid", &fakeEngines{}, &model.EnginesSpec{
			Targets: []model.EngineTargetSpec{{ID: "44444444", Kind: model.EngineKindPostgreSQL, Name: "x"}}},
			false, "invalid target", 0},
		{"a repeated id is invalid", &fakeEngines{}, &model.EnginesSpec{Targets: []model.EngineTargetSpec{ng, ng}},
			false, "invalid target", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Collectors{Host: fakeHost{}}
			if tt.collector != nil {
				c.Engines = tt.collector
			}
			result := Execute(context.Background(), c,
				model.Command{ID: "cmd-1", Kind: model.ConfigureEngines, Target: model.EnginesTarget, Engines: tt.spec}, nil)
			if result.OK != tt.wantOK || result.Error != tt.wantError {
				t.Fatalf("result = %+v, want ok %v error %q", result, tt.wantOK, tt.wantError)
			}
			if strings.Contains(result.Output+result.Error, "very-secret") {
				t.Errorf("the result carries a URL: %+v", result)
			}
			if f, ok := tt.collector.(*fakeEngines); ok && f != nil {
				if tt.wantOK && (f.configs != 1 || len(f.spec.Targets) != tt.wantCount) {
					t.Errorf("collector saw %d configs, %d targets; want 1, %d", f.configs, len(f.spec.Targets), tt.wantCount)
				}
				if !tt.wantOK && f.configs != 0 {
					t.Errorf("a refused command configured the collector")
				}
			}
			if tt.wantOK && !strings.Contains(result.Output, "targets") {
				t.Errorf("Output = %q, want the count of targets", result.Output)
			}
		})
	}
}

func TestBuildReport_Engines(t *testing.T) {
	samples := []model.EngineSample{{TargetID: "11111111", Kind: model.EngineKindNginx, Present: false}}
	t.Run("a build with no engines carries none", func(t *testing.T) {
		rep := BuildReport(context.Background(), "vtest", Collectors{Host: fakeHost{}}, nil)
		if rep.Engines != nil || rep.EnginesRevision != "" {
			t.Errorf("report = %+v %q", rep.Engines, rep.EnginesRevision)
		}
	})
	t.Run("samples and the revision the agent holds are carried", func(t *testing.T) {
		f := &fakeEngines{samples: samples, spec: model.EnginesSpec{Revision: "abcd"}}
		rep := BuildReport(context.Background(), "vtest", Collectors{Host: fakeHost{}, Engines: f}, nil)
		if len(rep.Engines) != 1 || rep.EnginesRevision != "abcd" {
			t.Errorf("report = %+v %q", rep.Engines, rep.EnginesRevision)
		}
	})
	t.Run("an agent holding a revision with no targets still says so", func(t *testing.T) {
		f := &fakeEngines{spec: model.EnginesSpec{Revision: "abcd"}}
		rep := BuildReport(context.Background(), "vtest", Collectors{Host: fakeHost{}, Engines: f}, nil)
		if rep.EnginesRevision != "abcd" {
			t.Errorf("revision = %q", rep.EnginesRevision)
		}
	})
}

func TestTimeoutForConfigureEngines(t *testing.T) {
	if got := timeoutFor(model.ConfigureEngines); got != commandTimeout {
		t.Errorf("timeoutFor = %v, want the ordinary command timeout %v", got, commandTimeout)
	}
}
