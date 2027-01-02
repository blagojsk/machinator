package hub_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/api"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

func TestRotatedHostToken(t *testing.T) {
	st, orgID, org := storetest.OrgFixture(t)
	ctx := context.Background()
	host, old, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	svc := hub.New(st, hub.Config{}, nil)
	srv := httptest.NewServer(api.New(svc, "v", nil))
	defer srv.Close()
	report := func(t *testing.T, token string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/agent/report",
			strings.NewReader(`{"host":{"hostname":"web-1.example.com"},"sample":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := report(t, old); code != http.StatusOK {
		t.Fatalf("before the rotation: %d", code)
	}
	secret, err := svc.RotateHostToken(ctx, host, "tester")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, token string
		want        int
	}{{"the old token", old, http.StatusUnauthorized}, {"the new token", secret, http.StatusOK}} {
		t.Run(tt.name, func(t *testing.T) {
			if code := report(t, tt.token); code != tt.want {
				t.Errorf("status = %d, want %d", code, tt.want)
			}
		})
	}
	after, err := org.HostByName(ctx, "web-1")
	if err != nil || after.ID != host.ID || after.OrgID != orgID {
		t.Errorf("host = %+v, %v; want id %s kept", after, err, host.ID)
	}
}
