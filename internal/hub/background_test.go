package hub

import (
	"sync"
	"sync/atomic"
	"testing"
)

func newBackgroundService() *Service {
	s := &Service{}
	s.bgIdle.L = &s.bgMu
	return s
}

func TestBackgroundWorkMayStartWhileWaiting(t *testing.T) {
	cases := []struct {
		name string
		// start is called once and starts the work, returning how many units of work will have run.
		start func(s *Service, ran *atomic.Int64, gate chan struct{}) int64
	}{
		{"none", func(*Service, *atomic.Int64, chan struct{}) int64 { return 0 }},
		{"one", func(s *Service, ran *atomic.Int64, _ chan struct{}) int64 {
			s.background(func() { ran.Add(1) })
			return 1
		}},
		{"work started from inside tracked work", func(s *Service, ran *atomic.Int64, _ chan struct{}) int64 {
			s.background(func() {
				ran.Add(1)
				s.background(func() {
					ran.Add(1)
					s.background(func() { ran.Add(1) })
				})
			})
			return 3
		}},
		{"work started from other goroutines while waiting", func(s *Service, ran *atomic.Int64, gate chan struct{}) int64 {
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-gate
					s.background(func() { ran.Add(1) })
				}()
			}
			s.background(func() {
				close(gate)
				wg.Wait()
			})
			return 8
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBackgroundService()
			var ran atomic.Int64
			want := tc.start(s, &ran, make(chan struct{}))
			s.waitBackground()
			if got := ran.Load(); got != want {
				t.Fatalf("ran = %d after waitBackground, want %d", got, want)
			}
			s.waitBackground()
		})
	}
}

// TestBackgroundWorkMayStartFromZeroWhileAWaiterIsParked starts work B from another goroutine at the moment the
// work the waiter is parked on finishes and the count falls to zero. A sync.WaitGroup is documented to forbid an Add
// from zero concurrent with a Wait and can panic here; the counter must not, and must still account for B. The
// waiter may return before B starts, which is allowed, so the test asserts only that nothing panics, that B ran
// and that a second wait sees it.
func TestBackgroundWorkMayStartFromZeroWhileAWaiterIsParked(t *testing.T) {
	for i := range 200 {
		s := newBackgroundService()
		var ran atomic.Int64
		finishing := make(chan struct{})
		release := make(chan struct{})
		s.background(func() {
			<-release
			close(finishing)
		})
		waiter := make(chan struct{})
		go func() {
			defer close(waiter)
			s.waitBackground()
		}()
		starter := make(chan struct{})
		go func() {
			defer close(starter)
			<-finishing
			s.background(func() { ran.Add(1) })
		}()
		close(release)
		<-waiter
		<-starter
		s.waitBackground()
		if got := ran.Load(); got != 1 {
			t.Fatalf("round %d: ran = %d after the second wait, want 1", i, got)
		}
	}
}
