package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// TestHubStopsWithAParkedPoll stops a hub while an agent's poll is parked: the poll is answered, not cut, and the hub
// exits cleanly long before its grace is over.
func TestHubStopsWithAParkedPoll(t *testing.T) {
	dsn := storetest.DSN(t)
	code, stdout, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	token := secretOf(t, stdout)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")

	type answer struct {
		status int
		body   string
		err    error
	}
	sent := make(chan struct{})
	polled := make(chan answer, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/agent/commands?wait=25", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		close(sent)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			polled <- answer{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		polled <- answer{resp.StatusCode, string(body), err}
	}()
	<-sent
	select {
	case a := <-polled:
		t.Fatalf("the poll did not park: %+v", a)
	case <-time.After(500 * time.Millisecond):
	}

	start := time.Now()
	cancel()
	waitExit(t, done)
	if took := time.Since(start); took > hubStopGrace/2 {
		t.Errorf("the hub took %s to stop, so it waited for the poll", took)
	}
	a := <-polled
	if a.err != nil || a.status != http.StatusOK || !strings.Contains(a.body, `"commands":[]`) {
		t.Errorf("the parked poll got %+v, want 200 with an empty list", a)
	}
}

// TestStopServerGrace covers the two ends of the grace: a request that finishes inside it, and one that does not.
func TestStopServerGrace(t *testing.T) {
	tests := []struct {
		name    string
		work    time.Duration
		grace   time.Duration
		wantErr bool
	}{
		{"a request finishes inside the grace", 50 * time.Millisecond, 5 * time.Second, false},
		{"a request outlives the grace", time.Minute, 100 * time.Millisecond, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			began, cut := make(chan struct{}), make(chan struct{})
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(began)
				select {
				case <-time.After(tt.work):
				case <-r.Context().Done():
					close(cut)
				}
			})}
			go func() { _ = srv.Serve(ln) }()
			go func() {
				resp, err := http.Get("http://" + ln.Addr().String())
				if err == nil {
					resp.Body.Close()
				}
			}()
			<-began

			err = stopServer(context.Background(), srv, tt.grace)
			if (err != nil) != tt.wantErr {
				t.Fatalf("stopServer = %v, want an error: %v", err, tt.wantErr)
			}
			if tt.wantErr {
				select {
				case <-cut:
				case <-time.After(5 * time.Second):
					t.Error("the request that outlived the grace was not cut")
				}
			}
		})
	}
}
