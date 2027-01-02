package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/api"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestRotationEndToEnd starts a hub over what an earlier release left, with a data key that is due: it re-encrypts
// every sealed row, those nothing reads any more included, and says so once in the event log it serves, and a second
// factor opens to the secret it had.
func TestRotationEndToEnd(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	org := st.Org(store.DefaultOrgID)
	var ids []string
	for _, name := range []string{"web-1", "relay-1"} {
		host, _, err := org.AddHost(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, host.ID)
	}
	storetest.EarlierRelease(t, st, store.DefaultOrgID, ids[0], ids[1])
	file := make([]byte, 32)
	if _, err := rand.Read(file); err != nil {
		t.Fatal(err)
	}
	st.Clock = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	if adopted, err := st.AdoptKeyFile(ctx, file, storetest.EarlierSecretsKey); err != nil || !adopted {
		t.Fatalf("AdoptKeyFile = %v, %v", adopted, err)
	}
	if err := st.UseKeyFiles(ctx, file); err != nil {
		t.Fatal(err)
	}
	st.Clock = time.Now
	user, _, err := st.CreateUser(ctx, store.NewUser{Email: "person@e2e.test"})
	if err != nil {
		t.Fatal(err)
	}
	const secret = "JBSWY3DPEHPK3PXP"
	if err := st.StartTOTPEnrolment(ctx, user.ID, secret, time.Now()); err != nil {
		t.Fatal(err)
	}
	before := storetest.Rows(t, st)

	svc := hub.New(st, hub.Config{SecretsRotateEvery: time.Hour, Logger: slog.New(slog.DiscardHandler)}, nil)
	server := httptest.NewServer(api.New(svc, "v-e2e", nil))
	t.Cleanup(server.Close)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = svc.Run(runCtx) }()
	t.Cleanup(func() { cancel(); <-done })

	token := mustToken(t, org, "reader", model.ScopeRead)
	rotated := func(es []model.Event) (n int) {
		for _, e := range es {
			if e.Subject == "secrets key" && e.Actor == "schedule" && strings.Contains(e.Message, "generation 2") {
				n++
			}
		}
		return n
	}
	url := server.URL + "/api/events?kind=action&limit=200"
	pollUntil[[]model.Event](t, url, token, 30*time.Second, func(es []model.Event) bool { return rotated(es) == 1 })

	after := storetest.Rows(t, st)
	for _, table := range []string{"variables", "cloud_credentials", "git_sources", "registries", "tunnel_credentials",
		"databases", "storage_targets", "engine_targets", "applications", "users"} {
		if after[table] == before[table] {
			t.Errorf("the rotation left %s as it was", table)
		}
	}
	if got, err := st.TOTPSecret(ctx, user.ID); err != nil || got != secret {
		t.Errorf("the second factor does not open to its secret after the rotation (error %v)", err)
	}
	status, body := doRequest(t, http.MethodGet, server.URL+"/api/hosts", token, nil)
	var hosts []json.RawMessage
	if err := json.Unmarshal(body, &hosts); status != http.StatusOK || err != nil || len(hosts) != 2 {
		t.Errorf("GET /api/hosts after the rotation = %d %s, want two hosts", status, bytes.TrimSpace(body))
	}
}
