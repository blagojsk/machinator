package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// githubFake is GitHub for the preview tests: the token exchange, the open pull request listing and the single
// read, with every path asked for kept so a test can say what was not asked.
type githubFake struct {
	server *httptest.Server
	mu     sync.Mutex
	open   []string       // the objects the listing answers, in order
	single map[int]string // the object a single read answers; a missing number is a 404
	// listStatus and singleStatus, when not 0, are answered instead.
	listStatus   int
	singleStatus int
	requests     []string
}

func newGitHubFake(t *testing.T) *githubFake {
	t.Helper()
	g := &githubFake{single: make(map[int]string)}
	g.server = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.server.Close)
	return g
}

func (g *githubFake) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requests = append(g.requests, r.Method+" "+r.URL.RequestURI())
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/access_tokens"):
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_minted"}`))
	case r.URL.Path == "/repos/acme/shop/pulls":
		if g.listStatus != 0 {
			http.Error(w, "the body GitHub wrote ghs_minted", g.listStatus)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		lo, hi := (page-1)*100, page*100
		if lo > len(g.open) {
			lo = len(g.open)
		}
		if hi > len(g.open) {
			hi = len(g.open)
		}
		_, _ = w.Write([]byte("[" + strings.Join(g.open[lo:hi], ",") + "]"))
	case strings.HasPrefix(r.URL.Path, "/repos/acme/shop/pulls/"):
		if g.singleStatus != 0 {
			http.Error(w, "the body GitHub wrote", g.singleStatus)
			return
		}
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/repos/acme/shop/pulls/"))
		body, ok := g.single[n]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	default:
		http.NotFound(w, r)
	}
}

func sha(c string) string { return strings.Repeat(c, 40) }

// previewFixture is a deploy fixture whose application is cloned from a GitHub App source, whose host serves a
// wildcard domain, and whose previews are on.
type previewFixture struct {
	*deployFixture
	gh     *githubFake
	agent  *deployAgent
	src    model.GitSource
	secret string
}

func newPreviewFixture(t *testing.T) *previewFixture {
	t.Helper()
	ctx := context.Background()
	f := newDeployFixture(t)
	gh := newGitHubFake(t)
	f.githubAPIBase, f.github = gh.server.URL, gh.server.Client()
	const secret = "s3cret"
	src, err := f.CreateGitHubAppSource(ctx, f.actor, "forge", "123456", "789", appKeyPEM(t), secret)
	if err != nil {
		t.Fatalf("CreateGitHubAppSource: %v", err)
	}
	app := f.app
	app.SourceID = src.ID
	app.Source = model.Source{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"}
	if f.app, err = f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if err := f.org.SetHostWildcard(ctx, f.host.ID, "preview.example.test"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	if err := f.org.SetHostProxy(ctx, f.host.ID, true, "ops@example.test"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}
	agent := &deployAgent{commit: sha("d")}
	startDeployAgent(t, f, agent, f.host.ID)
	pf := &previewFixture{deployFixture: f, gh: gh, agent: agent, src: src, secret: secret}
	settings := model.DefaultPreviewSettings()
	settings.ApplicationID, settings.Enabled, settings.HostID = f.app.ID, true, f.host.ID
	if _, err := f.org.SetPreviewSettings(ctx, settings); err != nil {
		t.Fatalf("SetPreviewSettings: %v", err)
	}
	if _, err := f.org.AddEnvironment(ctx, f.app.ProjectID, model.PreviewEnvironment); err != nil {
		t.Fatalf("AddEnvironment: %v", err)
	}
	return pf
}

// addPreview stores the preview of a pull request as an earlier release left it.
func (f *previewFixture) addPreview(t *testing.T, number int) model.Preview {
	t.Helper()
	ctx := context.Background()
	env, err := f.org.EnvironmentByName(ctx, f.app.ProjectID, model.PreviewEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	app := f.app
	app.Name, app.EnvironmentID = fmt.Sprintf("%s-pr-%d", f.app.Name, number), env.ID
	pv, _, err := f.org.CreatePreview(ctx, store.NewPreview{Application: app, BaseApplicationID: f.app.ID,
		Kind: model.PreviewPullRequest, Repository: "acme/shop", Number: number, Ref: "branch", Commit: sha("7"), MaxCount: 3})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	return pv
}

func (f *previewFixture) previews(t *testing.T) []model.Preview {
	t.Helper()
	rows, err := f.Previews(context.Background(), f.actor, PreviewFilter{})
	if err != nil {
		t.Fatalf("Previews: %v", err)
	}
	return rows
}

func TestPreviewVariables(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	for _, v := range []model.Variable{
		{Scope: model.OrganizationScope, Name: "ORG_SECRET", Value: "o", Secret: true},
		{Scope: model.ProjectScope, ScopeID: f.app.ProjectID, Name: "PROJECT_SECRET", Value: "p", Secret: true},
	} {
		if _, err := f.SetVariable(ctx, f.actor, v); err != nil {
			t.Fatal(err)
		}
	}
	env, err := f.org.EnvironmentByName(ctx, f.app.ProjectID, model.PreviewEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetVariable(ctx, f.actor, model.Variable{
		Scope: model.EnvironmentScope, ScopeID: env.ID, Name: "PREVIEW_ONLY", Value: "e"}); err != nil {
		t.Fatal(err)
	}
	names := func(app model.Application) map[string]bool {
		resolved, err := f.resolveVariables(ctx, f.org, app)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, v := range resolved {
			out[v.Name] = true
		}
		return out
	}
	preview, err := f.org.ApplicationByID(ctx, f.addPreview(t, 6).ApplicationID)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(preview); !got["PREVIEW_ONLY"] || got["ORG_SECRET"] || got["PROJECT_SECRET"] {
		t.Errorf("a preview's variables = %v, want the preview environment's alone", got)
	}
	if got := names(f.app); !got["ORG_SECRET"] || !got["PROJECT_SECRET"] {
		t.Errorf("the base application's variables lost their scopes: %v", got)
	}
}

// withAlertsOn makes the fixture's events open and resolve alerts, as the running hub's do.
func (f *previewFixture) withAlertsOn(t *testing.T) {
	t.Helper()
	notifier, err := alert.New(f.st, alert.Config{})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	f.Service.handler = alertingHandler{recorder: f.events, notifier: notifier}
}

// TestPreviewRuleOnlyKnowsWhatTheHubRemoved holds the rule against what else ends a compose project in eight hex
// characters: only a removing preview or a finished removal on that host makes a vanished stack "removed on purpose".
func TestPreviewRuleOnlyKnowsWhatTheHubRemoved(t *testing.T) {
	ctx := context.Background()
	f := newDestroyFixture(t)
	app, err := f.AddApplication(ctx, f.actor, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindCompose})
	if err != nil {
		t.Fatal(err)
	}
	labelled := func(project string) model.Container {
		c := container("shop-1", containerRunning)
		c.Labels = map[string]string{composeProjectLabel: project}
		return c
	}
	f.recordFinishedRemoval(finishedKey{kind: finishedPreview, org: f.host.OrgID, host: f.host.ID, subject: "0badf00d"})
	for _, tc := range []struct {
		name    string
		project string
		want    bool
	}{
		{"a database that is still there", f.stackOf(), false},
		{"an application that is still there", "shop-production-web-" + app.ID, false},
		{"an id nobody holds in a preview's project", "shop-preview-web-0cafe123", false},
		{"an id nobody holds outside the preview environment", "shop-production-web-0cafe123", false},
		{"a project that ends in no id", "shop-production-web", false},
		{"an id the hub finished removing from this host", "shop-preview-x-0badf00d", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.previewRemoved(ctx, f.host, labelled(tc.project)); got != tc.want {
				t.Errorf("previewRemoved = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPreviewsFilterAndReach(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.addPreview(t, 70)
	project := "shop"
	cases := []struct {
		name    string
		filter  PreviewFilter
		wantErr error
		want    int
	}{
		{"no filter", PreviewFilter{}, nil, 1},
		{"a project", PreviewFilter{Project: project}, nil, 1},
		{"a project and the base's environment", PreviewFilter{Project: project, Environment: "production"}, nil, 1},
		{"a project and the preview environment, which holds no base", PreviewFilter{Project: project, Environment: "preview"}, nil, 0},
		{"the application", PreviewFilter{Project: project, Environment: "production", Application: "storefront"}, nil, 1},
		{"an application and no project", PreviewFilter{Application: "storefront"}, ErrPreviewFilter, 0},
		{"an application and no environment", PreviewFilter{Project: project, Application: "storefront"}, ErrPreviewFilter, 0},
		{"an environment and no project", PreviewFilter{Environment: "preview"}, ErrPreviewFilter, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.Previews(ctx, f.actor, tc.filter)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && (got == nil || len(got) != tc.want)) {
				t.Errorf("Previews = %v, %v; want %d rows, err %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
	t.Run("a principal outside the project sees none and gets a 404 for one", func(t *testing.T) {
		outside := model.Principal{OrgID: f.orgID, Role: model.RoleOwner, Reach: model.ReachProjects(nil)}
		got, err := f.Previews(ctx, outside, PreviewFilter{})
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("Previews = %v, %v; want an empty list", got, err)
		}
		pv := f.previews(t)[0]
		if _, err := f.Preview(ctx, outside, pv.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Preview = %v, want ErrNotFound", err)
		}
		if _, err := f.RemovePreview(ctx, outside, pv.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RemovePreview = %v, want ErrNotFound", err)
		}
		viewer := model.Principal{OrgID: f.orgID, Role: model.RoleViewer,
			Reach: model.ReachProjects(map[string]model.Role{pv.ProjectID: model.RoleViewer})}
		if _, err := f.RemovePreview(ctx, viewer, pv.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("RemovePreview by a viewer = %v, want ErrForbidden", err)
		}
		if got := f.previews(t)[0]; got.Status != model.PreviewActive {
			t.Errorf("a refused removal changed the preview: %+v", got)
		}
	})
}

func TestAnUnrelatedStackThatVanishesStillAlerts(t *testing.T) {
	for _, project := range []string{
		"shop-preview-20250101", "shop-preview-x-deadbeef", "reports-20250101", "shop-deadbeef",
		"shop-production-web-deadbeef",
	} {
		t.Run(project, func(t *testing.T) {
			f := newPreviewFixture(t)
			f.withAlertsOn(t)
			c := container(project+"-web-1", containerRunning)
			c.Labels = map[string]string{composeProjectLabel: project}
			r := report()
			r.Containers = []model.Container{c}
			f.ingest(t, f.host, r)
			f.ingest(t, f.host, report())
			if got := len(eventsOfKind(t, f.fixture, model.EventContainerExited)); got != 1 {
				t.Errorf("%d container_exited events for a stack that left unasked, want 1", got)
			}
			if got := len(eventsOfKind(t, f.fixture, model.EventStackDegraded)); got != 1 {
				t.Errorf("%d stack_degraded events for a stack that left unasked, want 1", got)
			}
		})
	}
}

func TestEmitWritesTheEventOfACancelledRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		emit func(f *previewFixture, ctx context.Context)
	}{
		{"emit", func(f *previewFixture, ctx context.Context) {
			f.emit(ctx, f.actor.OrgID, model.Event{Kind: model.EventAction, Subject: "s", Message: "cancelled emit",
				Severity: model.Info, Actor: "a"})
		}},
		{"action", func(f *previewFixture, ctx context.Context) {
			f.action(ctx, f.actor, "s", "cancelled emit")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreviewFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			tc.emit(f, ctx)
			for _, e := range eventsOfKind(t, f.fixture, model.EventAction) {
				if e.Message == "cancelled emit" {
					return
				}
			}
			t.Error("the event of a cancelled request was not stored")
		})
	}
}
