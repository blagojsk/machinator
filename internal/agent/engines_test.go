package agent

import (
	"context"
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
