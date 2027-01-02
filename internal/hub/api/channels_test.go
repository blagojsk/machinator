package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestChannels(t *testing.T) {
	h := newTestHub(t)

	newChannel := map[string]any{
		"name":   "ops",
		"kind":   "webhook",
		"config": map[string]string{"url": "https://ops.example.com/hook"},
	}

	resp := h.do("POST", "/api/channels", h.readToken, newChannel)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/channels", h.actToken, newChannel)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.Channel](t, resp)
	if !created.Enabled {
		t.Error("Enabled defaulted to false, want true")
	}
	if created.Config["url"] != "<redacted>" {
		t.Errorf("config = %+v, want url redacted -- secrets never appear in an API response", created.Config)
	}

	resp = h.do("POST", "/api/channels", h.actToken, map[string]any{"name": "bad", "kind": "carrier-pigeon"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with an unknown kind: status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
	resp.Body.Close()

	list := decode[[]model.Channel](t, h.do("GET", "/api/channels", h.readToken, nil))
	if len(list) != 1 || list[0].Name != "ops" {
		t.Fatalf("channels = %+v, want the one that was added", list)
	}
	if list[0].Config["url"] != "<redacted>" {
		t.Errorf("config = %+v, want url redacted", list[0].Config)
	}

	id := strconv.FormatInt(created.ID, 10)
	resp = h.do("DELETE", "/api/channels/"+id, h.readToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/channels/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/channels/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()
}

// fakeTester is the hub.ChannelTester a test drives directly, without a
// network call. It also implements hub.EventHandler with a no-op Handle,
// the minimum hub.New needs to accept it as the service's notifier.
type fakeTester struct{ err error }

func (f *fakeTester) Handle(context.Context, string, model.Event) error { return nil }
func (f *fakeTester) SendTest(context.Context, string, int64) error     { return f.err }

// TestTestChannelEndpoint drives POST /api/channels/{id}/test against a
// fakeTester rather than newTestHub's nil notifier, since that endpoint has
// nothing to answer without one.
func TestTestChannelEndpoint(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	tester := &fakeTester{}
	svc := hub.New(st, hub.Config{}, tester)
	server := httptest.NewServer(New(svc, testVersion, nil))
	t.Cleanup(server.Close)

	ctx := context.Background()
	ch, err := org.AddChannel(ctx, model.Channel{
		Name: "ops", Kind: model.ChannelWebhook, Config: map[string]string{"url": "https://x"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	_, actSecret, err := org.CreateToken(ctx, "actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	post := func(path, bearer string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, server.URL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}

	id := strconv.FormatInt(ch.ID, 10)

	t.Run("a successful delivery reports ok", func(t *testing.T) {
		resp := post("/api/channels/"+id+"/test", actSecret)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
		}
		res := decode[hub.ChannelTestResult](t, resp)
		if !res.OK || res.Error != "" {
			t.Errorf("result = %+v, want ok with no error", res)
		}
	})

	t.Run("a failed delivery is a 200 with ok false, not an HTTP error", func(t *testing.T) {
		tester.err = errors.New("dial tcp: connection refused")
		resp := post("/api/channels/"+id+"/test", actSecret)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
		}
		res := decode[hub.ChannelTestResult](t, resp)
		if res.OK || res.Error == "" {
			t.Errorf("result = %+v, want ok false with a reason", res)
		}
	})

	t.Run("an unknown channel is not found", func(t *testing.T) {
		resp := post("/api/channels/999/test", actSecret)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNotFound)
		}
	})
}
