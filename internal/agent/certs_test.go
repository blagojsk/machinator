package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// hangingCerts is a CertificateCollector whose lookups never finish, as a dead origin's would.
type hangingCerts struct {
	results []model.Certificate
	started chan struct{}
}

func (h *hangingCerts) Watch(ctx context.Context) {
	close(h.started)
	<-ctx.Done()
}

func (h *hangingCerts) Results() []model.Certificate { return h.results }

func TestBuildReport_Certificates(t *testing.T) {
	after := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name    string
		certs   CertificateCollector
		wantNil bool
		want    int
	}{
		{"no collector says nothing", nil, true, 0},
		{"a collector with nothing to report yet says nothing", &hangingCerts{}, true, 0},
		{"results are carried", &hangingCerts{results: []model.Certificate{{Name: "a.example.net", NotAfter: &after}}},
			false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := BuildReport(context.Background(), "vtest", Collectors{Host: fakeHost{}, Certs: tt.certs}, nil)
			if (rep.Certificates == nil) != tt.wantNil || len(rep.Certificates) != tt.want {
				t.Errorf("Certificates = %#v", rep.Certificates)
			}
		})
	}
}

// TestRun_ReportsDoNotWaitOnCertificateLookups drives the reporter beside a collector whose lookups never end.
func TestRun_ReportsDoNotWaitOnCertificateLookups(t *testing.T) {
	useFastTimings(t)
	var (
		mu    sync.Mutex
		posts int
		two   = make(chan struct{})
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		var rep model.Report
		_ = json.NewDecoder(r.Body).Decode(&rep)
		mu.Lock()
		posts++
		if posts == 2 {
			close(two)
		}
		mu.Unlock()
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	certs := &hangingCerts{started: make(chan struct{})}
	cfg := testConfig(srv.URL)
	cancel, done := startAgent(cfg, Collectors{Host: fakeHost{}, Certs: certs})
	defer stopAgent(t, cancel, done)

	select {
	case <-certs.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the lookups were not started")
	}
	select {
	case <-two:
	case <-time.After(5 * time.Second):
		t.Fatal("reports did not go out while a lookup hung")
	}
}
