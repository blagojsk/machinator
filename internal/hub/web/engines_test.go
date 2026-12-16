package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

const engineSecret = "s3cr3t-engine-pw"

func (f *fixture) useSecretsKey(t *testing.T) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	if err := f.st.UseSecretsKey(base64.StdEncoding.EncodeToString(key)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
}

func TestEnginesOnTheHostPage(t *testing.T) {
	f := newFixture(t)
	f.useSecretsKey(t)
	operator := f.signIn(t, f.operator)
	viewer := f.signIn(t, f.member)
	page := "/hosts/" + f.hostName

	t.Run("an operator sees the form and a viewer sees neither the form nor a remove button", func(t *testing.T) {
		rec := f.post(t, page+"/engines", url.Values{"kind": {"nginx"}, "name": {"web"}}, operator)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("set = %d, body: %s", rec.Code, rec.Body)
		}
		op := f.get(t, page, operator).Body.String()
		if !strings.Contains(op, `class="engine-form"`) || !strings.Contains(op, `type="password"`) ||
			!strings.Contains(op, "/engines/web/remove") || !strings.Contains(op, "web") {
			t.Errorf("the operator's page lacks the form or the remove button")
		}
		vw := f.get(t, page, viewer).Body.String()
		if strings.Contains(vw, `class="engine-form"`) || strings.Contains(vw, "/engines/web/remove") ||
			!strings.Contains(vw, `data-engine="web"`) {
			t.Errorf("the viewer's page shows a control, or hides the list")
		}
	})

	t.Run("the chart script names each line by the label the server sends", func(t *testing.T) {
		body := f.get(t, page, viewer).Body.String()
		if strings.Contains(body, `label: ""`) || !strings.Contains(body, "s.label") {
			t.Errorf("the page builds engine chart series without the labels of the metrics JSON")
		}
	})

	t.Run("a viewer posting either write is refused", func(t *testing.T) {
		if rec := f.post(t, page+"/engines", url.Values{"kind": {"nginx"}, "name": {"x"}}, viewer); rec.Code != http.StatusForbidden {
			t.Errorf("a viewer's set = %d, want 403", rec.Code)
		}
		if rec := f.post(t, page+"/engines/web/remove", url.Values{}, viewer); rec.Code != http.StatusForbidden {
			t.Errorf("a viewer's remove = %d, want 403", rec.Code)
		}
	})

	t.Run("a URL is accepted, never echoed, and the field is never filled from a stored value", func(t *testing.T) {
		form := url.Values{"kind": {"postgresql"}, "name": {"external"},
			"url": {"postgres://monitor:" + engineSecret + "@db.internal/app"}}
		rec := f.post(t, page+"/engines", form, operator)
		if rec.Code != http.StatusSeeOther || strings.Contains(rec.Body.String(), engineSecret) {
			t.Fatalf("set = %d, body: %s", rec.Code, rec.Body)
		}
		body := f.get(t, page, operator).Body.String()
		if strings.Contains(body, engineSecret) || strings.Contains(body, "db.internal") {
			t.Errorf("the page carries the URL")
		}
	})

	t.Run("a refusal is a 400 with its sentence", func(t *testing.T) {
		rec := f.post(t, page+"/engines", url.Values{"kind": {"postgresql"}, "name": {"p"}}, operator)
		if rec.Code != http.StatusBadRequest ||
			!strings.Contains(rec.Body.String(), "a postgresql engine takes exactly one of database and url") {
			t.Errorf("set = %d, body: %s", rec.Code, rec.Body)
		}
	})

	t.Run("each write leaves an action event naming the actor and not the URL", func(t *testing.T) {
		events, err := f.org.Events(context.Background(), store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		var named int
		for _, e := range events {
			if strings.Contains(e.Message, "engine ") {
				named++
				if e.Actor == "" || strings.Contains(e.Message, engineSecret) {
					t.Errorf("event = %+v", e)
				}
			}
		}
		if named != 2 {
			t.Errorf("%d engine events, want 2", named)
		}
	})

	t.Run("remove", func(t *testing.T) {
		if rec := f.post(t, page+"/engines/web/remove", url.Values{}, operator); rec.Code != http.StatusSeeOther {
			t.Fatalf("remove = %d", rec.Code)
		}
		if strings.Contains(f.get(t, page, operator).Body.String(), `data-engine="web"`) {
			t.Errorf("the target is still listed")
		}
		if rec := f.post(t, page+"/engines/web/remove", url.Values{}, operator); rec.Code != http.StatusNotFound {
			t.Errorf("a second remove = %d, want 404", rec.Code)
		}
	})

	t.Run("another organization's host is 404", func(t *testing.T) {
		if rec := f.post(t, "/hosts/"+f.otherHostName+"/engines", url.Values{"kind": {"nginx"}, "name": {"x"}}, operator); rec.Code != http.StatusNotFound {
			t.Errorf("set on another organization's host = %d, want 404", rec.Code)
		}
	})
}

func TestEnginesNoticed(t *testing.T) {
	f := newFixture(t)
	owner := f.signIn(t, f.owner)
	host, err := f.org.HostByName(context.Background(), f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if strings.Contains(f.get(t, "/hosts/"+f.hostName, owner).Body.String(), "looks like it runs PostgreSQL") {
		t.Fatal("the hint appears with nothing running")
	}
	if _, err := f.svc.Ingest(context.Background(), host, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true,
		Containers: []model.Container{{ID: "pg", Name: "pg", Image: "postgres:16", State: "running"}},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if !strings.Contains(f.get(t, "/hosts/"+f.hostName, owner).Body.String(), "looks like it runs PostgreSQL") {
		t.Error("a running postgres image is not noticed")
	}
}

func TestEngineMetricsJSON(t *testing.T) {
	f := newFixture(t)
	owner := f.signIn(t, f.owner)
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if rec := f.post(t, "/hosts/"+f.hostName+"/engines", url.Values{"kind": {"nginx"}, "name": {"web"}}, owner); rec.Code != http.StatusSeeOther {
		t.Fatalf("set = %d", rec.Code)
	}
	target, err := f.org.EngineTargetByName(ctx, host.ID, "web")
	if err != nil {
		t.Fatalf("EngineTargetByName: %v", err)
	}
	now := time.Now().UTC()
	if _, err := f.org.AddEngineSamples(ctx, host.ID, []model.EngineSample{
		{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-2 * time.Minute), Present: true,
			Nginx: &model.NginxSample{ActiveConnections: 7, Waiting: 2}},
		{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-time.Minute), Present: false},
	}); err != nil {
		t.Fatalf("AddEngineSamples: %v", err)
	}
	base := "/ui/hosts/" + f.hostName + "/engines/web/metrics.json"

	rec := f.get(t, base+"?since=1h&step=60", owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics.json = %d; body: %s", rec.Code, rec.Body)
	}
	var got engineMetricsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v; body: %s", err, rec.Body)
	}
	if len(got.T) != 2 || got.Present[0] != true || got.Present[1] != false {
		t.Fatalf("response = %+v", got)
	}
	if got.Series[0].Values[0] == nil || *got.Series[0].Values[0] != 7 || got.Series[0].Values[1] != nil {
		t.Errorf("series = %+v, want 7 then a gap", got.Series[0])
	}
	if !strings.Contains(rec.Body.String(), "null") {
		t.Errorf("the gap is not a null: %s", rec.Body)
	}

	for name, c := range map[string]struct {
		path   string
		cookie *http.Cookie
		want   int
	}{
		"no session":                {base, nil, http.StatusUnauthorized},
		"a bad since":               {base + "?since=garbage", owner, http.StatusBadRequest},
		"a bad step":                {base + "?step=0", owner, http.StatusBadRequest},
		"an unknown target":         {"/ui/hosts/" + f.hostName + "/engines/nothing/metrics.json", owner, http.StatusNotFound},
		"another organization host": {"/ui/hosts/" + f.otherHostName + "/engines/web/metrics.json", owner, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			var cookies []*http.Cookie
			if c.cookie != nil {
				cookies = append(cookies, c.cookie)
			}
			if rec := f.get(t, c.path, cookies...); rec.Code != c.want {
				t.Errorf("GET %s = %d, want %d", c.path, rec.Code, c.want)
			}
		})
	}
}

// TestEngineMetricsSeriesAreLabelled holds what the chart legend reads: every series of a kind carries its field's
// name, in the order the chart draws them, and none is empty.
func TestEngineMetricsSeriesAreLabelled(t *testing.T) {
	tests := []struct {
		kind model.EngineKind
		want []string
	}{
		{model.EngineKindPostgreSQL, []string{"connections used", "connections allowed"}},
		{model.EngineKindNginx, []string{"active", "reading", "writing", "waiting"}},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			raw, err := json.Marshal(newEngineMetricsJSON(tt.kind, nil))
			if err != nil {
				t.Fatal(err)
			}
			var got engineMetricsJSON
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			var labels []string
			for _, s := range got.Series {
				labels = append(labels, s.Label)
			}
			if strings.Join(labels, ",") != strings.Join(tt.want, ",") {
				t.Errorf("labels = %q, want %q", labels, tt.want)
			}
		})
	}
}
