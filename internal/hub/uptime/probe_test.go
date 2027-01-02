package uptime

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// newChecker opens a fresh database and builds a Checker against it, dropping
// the database when the test ends. The Checker itself reads across every
// organization, so it takes the whole store; a test that seeds a check or
// reads its results back needs an organization to do it in, which is what the
// second return is.
func newChecker(t *testing.T, sink EventSink, cfg Config) (*Checker, *store.OrgStore) {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)
	return New(st, sink, cfg), org
}

// fakeSink records every event handed to it, safe for concurrent use since
// Run's checks probe and emit from their own goroutines.
type fakeSink struct {
	mu     sync.Mutex
	events []model.Event
}

var _ EventSink = (*fakeSink)(nil)

func (f *fakeSink) Emit(_ context.Context, _ string, e model.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
	return nil
}

func (f *fakeSink) snapshot() []model.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]model.Event, len(f.events))
	copy(out, f.events)
	return out
}

// closedPortURL returns a URL nothing is listening on: a listener is opened
// and immediately closed, so the port is real but refuses every connection.
func closedPortURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return "http://" + addr + "/"
}

func TestProbe(t *testing.T) {
	// A couple of milliseconds of handler latency makes LatencyMS reliably
	// positive instead of leaving it to how fast localhost happens to be.
	respond := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(2 * time.Millisecond)
			w.WriteHeader(status)
		}
	}
	okServer := httptest.NewServer(respond(http.StatusOK))
	t.Cleanup(okServer.Close)
	errorServer := httptest.NewServer(respond(http.StatusServiceUnavailable))
	t.Cleanup(errorServer.Close)
	notFoundServer := httptest.NewServer(respond(http.StatusNotFound))
	t.Cleanup(notFoundServer.Close)
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(slowServer.Close)

	c, _ := newChecker(t, &fakeSink{}, Config{})

	tests := []struct {
		name        string
		chk         model.Check
		wantOK      bool
		wantStatus  int
		wantErrSub  string // substring the Error must contain; "" skips the check
		wantNoError bool
		wantErr     bool // Error must be non-empty, text unchecked
		wantLatency bool
	}{
		{
			name:        "200 is ok",
			chk:         model.Check{ID: 1, URL: okServer.URL, TimeoutSeconds: 2},
			wantOK:      true,
			wantStatus:  http.StatusOK,
			wantNoError: true,
			wantLatency: true,
		},
		{
			name:        "503 is not ok",
			chk:         model.Check{ID: 2, URL: errorServer.URL, TimeoutSeconds: 2},
			wantOK:      false,
			wantStatus:  http.StatusServiceUnavailable,
			wantNoError: true,
			wantLatency: true,
		},
		{
			name:        "expect status matches",
			chk:         model.Check{ID: 3, URL: notFoundServer.URL, TimeoutSeconds: 2, ExpectStatus: http.StatusNotFound},
			wantOK:      true,
			wantStatus:  http.StatusNotFound,
			wantNoError: true,
			wantLatency: true,
		},
		{
			name:       "past its timeout",
			chk:        model.Check{ID: 4, URL: slowServer.URL, TimeoutSeconds: 1},
			wantOK:     false,
			wantStatus: 0,
			wantErrSub: "timeout",
		},
		{
			name:       "unreachable",
			chk:        model.Check{ID: 5, URL: closedPortURL(t), TimeoutSeconds: 2},
			wantOK:     false,
			wantStatus: 0,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := c.Probe(context.Background(), tc.chk)

			if result.OK != tc.wantOK {
				t.Errorf("OK = %v, want %v", result.OK, tc.wantOK)
			}
			if result.Status != tc.wantStatus {
				t.Errorf("Status = %d, want %d", result.Status, tc.wantStatus)
			}
			if result.CheckID != tc.chk.ID {
				t.Errorf("CheckID = %d, want %d", result.CheckID, tc.chk.ID)
			}
			if result.At.IsZero() {
				t.Error("At is zero")
			}
			if tc.wantNoError && result.Error != "" {
				t.Errorf("Error = %q, want none", result.Error)
			}
			if tc.wantErrSub != "" && !strings.Contains(result.Error, tc.wantErrSub) {
				t.Errorf("Error = %q, want substring %q", result.Error, tc.wantErrSub)
			}
			if tc.wantErr && result.Error == "" {
				t.Error("Error is empty, want a message")
			}
			if tc.wantLatency && result.LatencyMS <= 0 {
				t.Errorf("LatencyMS = %d, want > 0", result.LatencyMS)
			}
		})
	}
}
