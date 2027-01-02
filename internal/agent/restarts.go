package agent

import (
	"strings"
	"sync"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// restartTracker holds, in memory, the last restart count of each unit and container that a report the hub
// accepted carried, and turns the next report's counts into the rise since.
type restartTracker struct {
	mu         sync.Mutex
	units      map[string]int
	containers map[string]int
}

func newRestartTracker() *restartTracker {
	return &restartTracker{units: map[string]int{}, containers: map[string]int{}}
}

// annotate sets RestartsSince on rep's units and container samples from the baselines and returns the commit that
// replaces the baselines with these counts. A name with no baseline, or a count below it, reports 0. A unit with no
// entry in unitCounts is left alone and its baseline stays.
func (t *restartTracker) annotate(rep *model.Report, unitCounts map[string]int) (commit func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	nextUnits := map[string]int{}
	for i := range rep.Units {
		u := &rep.Units[i]
		if strings.HasSuffix(u.Name, ".timer") {
			continue
		}
		n, ok := unitCounts[u.Name]
		if !ok {
			continue
		}
		u.RestartsSince = rise(t.units, u.Name, n)
		nextUnits[u.Name] = n
	}
	nextContainers := map[string]int{}
	for i := range rep.ContainerSamples {
		s := &rep.ContainerSamples[i]
		s.RestartsSince = rise(t.containers, s.Name, s.Restarts)
		nextContainers[s.Name] = s.Restarts
	}
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		for name, n := range nextUnits {
			t.units[name] = n
		}
		for name, n := range nextContainers {
			t.containers[name] = n
		}
	}
}

func rise(baseline map[string]int, name string, now int) int {
	if prev, ok := baseline[name]; ok && now > prev {
		return now - prev
	}
	return 0
}
