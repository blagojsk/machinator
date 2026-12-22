package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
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

func (g *githubFake) asked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

func (g *githubFake) set(open []string, single map[int]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open, g.single = open, single
}

// pullJSON is a pull request object as GitHub sends it, with a title that must never be read.
func pullJSON(number int, state, branch, sha, headRepo, baseRef string) string {
	head := "null"
	if headRepo != "" {
		head = fmt.Sprintf(`{"full_name":%q}`, headRepo)
	}
	return fmt.Sprintf(`{"number":%d,"state":%q,"title":"x\nrm -rf /","head":{"ref":%q,"sha":%q,"repo":%s},`+
		`"base":{"ref":%q,"repo":{"full_name":"acme/shop"}}}`, number, state, branch, sha, head, baseRef)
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
	pf.setSettings(t, func(u *PreviewSettingsUpdate) {})
	return pf
}

// setSettings enables previews on the fixture's host and applies tune to the update.
func (f *previewFixture) setSettings(t *testing.T, tune func(*PreviewSettingsUpdate)) model.PreviewSettings {
	t.Helper()
	yes, host := true, f.host.ID
	in := PreviewSettingsUpdate{Enabled: &yes, Host: &host}
	tune(&in)
	got, err := f.SetPreviewSettings(context.Background(), f.actor, f.app.ID, in)
	if err != nil {
		t.Fatalf("SetPreviewSettings: %v", err)
	}
	return got
}

// hook delivers a signed pull_request webhook.
func (f *previewFixture) hook(t *testing.T, event, body string) ([]model.Deployment, error) {
	t.Helper()
	return f.GitHubHookDeploy(context.Background(), f.src.ID, event, signBody(f.secret, []byte(body)), []byte(body))
}

func (f *previewFixture) pullRequestEvent(number int, state, branch, sha, headRepo, baseRef string) string {
	return fmt.Sprintf(`{"action":"synchronize","repository":{"full_name":"acme/shop"},"pull_request":%s}`,
		pullJSON(number, state, branch, sha, headRepo, baseRef))
}

func (f *previewFixture) previews(t *testing.T) []model.Preview {
	t.Helper()
	rows, err := f.Previews(context.Background(), f.actor, PreviewFilter{})
	if err != nil {
		t.Fatalf("Previews: %v", err)
	}
	return rows
}

// settledPreview waits for the preview's application to have n finished deployments and then for the hub's own
// background work to finish: the preview is stamped, its address chosen and its routes sent after the deployment
// is recorded as done, on goroutines the deployment started.
func (f *previewFixture) settledPreview(t *testing.T, pv model.Preview, n int) []model.Deployment {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := f.Deployments(context.Background(), f.actor, pv.ApplicationID, 0)
		if err != nil {
			t.Fatalf("Deployments: %v", err)
		}
		done := 0
		for _, d := range rows {
			if d.Status.Done() {
				done++
			}
		}
		if done >= n && len(rows) == n {
			f.waitBackground()
			return rows
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d finished deployment(s) of %s", n, pv.Name)
	return nil
}

func (f *previewFixture) removeCommands() []model.Command {
	var out []model.Command
	for _, c := range f.agent.commands() {
		if c.Kind == model.RemoveApplication {
			out = append(out, c)
		}
	}
	return out
}

func TestPreviewSettings(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	yes, no := true, false

	t.Run("enabling creates the preview environment once and records who", func(t *testing.T) {
		env, err := f.org.EnvironmentByName(ctx, f.app.ProjectID, model.PreviewEnvironment)
		if err != nil {
			t.Fatalf("the preview environment was not made: %v", err)
		}
		if env.ProjectID != f.app.ProjectID {
			t.Errorf("environment = %+v", env)
		}
		var added int
		for _, e := range eventsOfKind(t, f.fixture, model.EventAction) {
			if strings.Contains(e.Message, "environment preview added by deployer") {
				added++
			}
		}
		if added != 1 {
			t.Errorf("%d events say the environment was added, want 1", added)
		}
	})

	t.Run("an application with no row reads as the defaults, disabled", func(t *testing.T) {
		other, err := f.AddApplication(ctx, f.actor, model.Application{
			ProjectID: f.app.ProjectID, EnvironmentID: f.app.EnvironmentID, Name: "other", Kind: model.KindCompose})
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.PreviewSettings(ctx, f.actor, other.ID)
		want := model.DefaultPreviewSettings()
		want.ApplicationID = other.ID
		if err != nil || got != want {
			t.Errorf("settings = %+v, %v; want %+v", got, err, want)
		}
	})

	t.Run("who may write them", func(t *testing.T) {
		viewer := model.Principal{OrgID: f.orgID, Role: model.RoleViewer, Reach: model.ReachAll()}
		operator := model.Principal{OrgID: f.orgID, Role: model.RoleViewer,
			Reach: model.ReachProjects(map[string]model.Role{f.app.ProjectID: model.RoleOperator})}
		outside := model.Principal{OrgID: f.orgID, Role: model.RoleOwner, Reach: model.ReachProjects(nil)}
		for _, tc := range []struct {
			name string
			p    model.Principal
			want error
		}{
			{"a viewer", viewer, ErrForbidden},
			{"an operator with one grant", operator, ErrForbidden},
			{"a principal outside the project", outside, store.ErrNotFound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := f.SetPreviewSettings(ctx, tc.p, f.app.ID, PreviewSettingsUpdate{Enabled: &no})
				if !errors.Is(err, tc.want) {
					t.Errorf("err = %v, want %v", err, tc.want)
				}
			})
		}
		if got, _ := f.PreviewSettings(ctx, f.actor, f.app.ID); !got.Enabled {
			t.Error("a refused write changed the settings")
		}
	})

	t.Run("the host and the kind are checked", func(t *testing.T) {
		bare := f.addHost(t, "bare")
		tunneled := f.addHost(t, "tunneled")
		if err := f.org.SetHostWildcard(ctx, tunneled.ID, "t.example.test"); err != nil {
			t.Fatal(err)
		}
		if err := f.org.SetHostProxy(ctx, tunneled.ID, true, "ops@example.test"); err != nil {
			t.Fatal(err)
		}
		cred, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "cred", model.TunnelCredentialConfig{}, "", tunneled.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.org.SetHostTunnel(ctx, tunneled.ID, cred.ID, "h.example.test", "tun"); err != nil {
			t.Fatal(err)
		}
		proxyOff := f.addHost(t, "proxyoff")
		if err := f.org.SetHostWildcard(ctx, proxyOff.ID, "p.example.test"); err != nil {
			t.Fatal(err)
		}
		image, err := f.AddApplication(ctx, f.actor, model.Application{
			ProjectID: f.app.ProjectID, EnvironmentID: f.app.EnvironmentID, Name: "img", Kind: model.KindImage})
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			app  string
			host string
			want error
			text string
		}{
			{"no wildcard domain", f.app.ID, bare.ID, ErrPreviewHost,
				"the preview host needs a wildcard domain and its proxy on"},
			{"a wildcard domain with the proxy off", f.app.ID, proxyOff.ID, ErrPreviewHost,
				"the preview host needs a wildcard domain and its proxy on"},
			{"a host behind a tunnel", f.app.ID, tunneled.ID, ErrPreviewHostTunnel,
				"the preview host is reached through a tunnel"},
			{"an image application", image.ID, f.host.ID, ErrPreviewKind,
				"previews need an application that is cloned"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := f.SetPreviewSettings(ctx, f.actor, tc.app, PreviewSettingsUpdate{Enabled: &yes, Host: &tc.host})
				if !errors.Is(err, tc.want) {
					t.Errorf("err = %v, want %v", err, tc.want)
				}
				if err != nil && err.Error() != tc.text {
					t.Errorf("text = %q, want %q", err.Error(), tc.text)
				}
			})
		}
	})

	t.Run("a value out of range is refused", func(t *testing.T) {
		zero := 0
		_, err := f.SetPreviewSettings(ctx, f.actor, f.app.ID, PreviewSettingsUpdate{MaxCount: &zero})
		if !errors.Is(err, model.ErrInvalidPreview) {
			t.Errorf("err = %v, want ErrInvalidPreview", err)
		}
	})
}

func TestPullRequestWebhook(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)

	t.Run("an opened pull request makes one preview and deploys its head", func(t *testing.T) {
		rows, err := f.hook(t, "pull_request", f.pullRequestEvent(12, "open", "feature", sha("a"), "acme/shop", "main"))
		if err != nil || len(rows) != 1 {
			t.Fatalf("hook = %v, %v; want one deployment", rows, err)
		}
		pvs := f.previews(t)
		if len(pvs) != 1 || pvs[0].Name != "storefront-pr-12" || pvs[0].Status != model.PreviewActive ||
			pvs[0].Commit != sha("a") {
			t.Fatalf("previews = %+v", pvs)
		}
		done := f.settledPreview(t, pvs[0], 1)
		if done[0].Status != model.DeploymentSucceeded || done[0].Actor != HookActor {
			t.Errorf("deployment = %+v", done[0])
		}
		app, err := f.org.ApplicationByID(ctx, pvs[0].ApplicationID)
		if err != nil || app.PreviewOf != f.app.ID || model.DeploySourceOf(app.Source).Ref != "feature" ||
			len(app.Hosts) != 1 || app.Hosts[0] != f.host.ID {
			t.Errorf("application = %+v, %v", app, err)
		}
		var spec *model.DeploySpec
		for _, c := range f.agent.commands() {
			if c.Kind == model.DeployApplication && c.Deploy.ApplicationID == pvs[0].ApplicationID {
				spec = c.Deploy
			}
		}
		if spec == nil || spec.Ref != sha("a") || spec.Environment != model.PreviewEnvironment {
			t.Errorf("deploy spec = %+v", spec)
		}
	})

	t.Run("the same head twice deploys once", func(t *testing.T) {
		rows, err := f.hook(t, "pull_request", f.pullRequestEvent(12, "open", "feature", sha("a"), "acme/shop", "main"))
		if err != nil || len(rows) != 0 {
			t.Errorf("hook = %v, %v; want nothing", rows, err)
		}
		if got := len(f.previews(t)); got != 1 {
			t.Errorf("%d previews, want 1", got)
		}
	})

	t.Run("a new head deploys it again", func(t *testing.T) {
		rows, err := f.hook(t, "pull_request", f.pullRequestEvent(12, "open", "feature", sha("b"), "acme/shop", "main"))
		if err != nil || len(rows) != 1 {
			t.Fatalf("hook = %v, %v; want one deployment", rows, err)
		}
		pv := f.previews(t)[0]
		if pv.Commit != sha("b") {
			t.Errorf("commit = %s", pv.Commit)
		}
		f.settledPreview(t, pv, 2)
	})

	t.Run("a push to the preview's branch deploys nothing", func(t *testing.T) {
		before := len(f.agent.commands())
		body := pushBody("refs/heads/feature", sha("c"), `[]`)
		rows, err := f.hook(t, "push", body)
		if err != nil || len(rows) != 0 {
			t.Errorf("push = %v, %v", rows, err)
		}
		if after := len(f.agent.commands()); after != before {
			t.Errorf("a push sent %d commands", after-before)
		}
	})

	t.Run("what is not previewed", func(t *testing.T) {
		for _, tc := range []struct {
			name, body string
		}{
			{"a fork", f.pullRequestEvent(20, "open", "feature", sha("a"), "someone/shop", "main")},
			{"a deleted fork", f.pullRequestEvent(21, "open", "feature", sha("a"), "", "main")},
			{"another base branch", f.pullRequestEvent(22, "open", "feature", sha("a"), "acme/shop", "develop")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rows, err := f.hook(t, "pull_request", tc.body)
				if err != nil || len(rows) != 0 {
					t.Errorf("hook = %v, %v", rows, err)
				}
				if got := len(f.previews(t)); got != 1 {
					t.Errorf("%d previews, want the one", got)
				}
			})
		}
	})

	t.Run("a closed pull request marks its preview removing", func(t *testing.T) {
		if _, err := f.hook(t, "pull_request", f.pullRequestEvent(12, "closed", "feature", sha("b"), "acme/shop", "main")); err != nil {
			t.Fatal(err)
		}
		pv := f.previews(t)[0]
		if pv.Status != model.PreviewRemoving || pv.RemovalReason != model.RemovalClosed {
			t.Errorf("preview = %+v", pv)
		}
	})

	t.Run("another event is acknowledged and ignored", func(t *testing.T) {
		rows, err := f.hook(t, "ping", `{"zen":"x"}`)
		if err != nil || rows == nil || len(rows) != 0 {
			t.Errorf("ping = %v, %v; want an empty list", rows, err)
		}
	})

	t.Run("an unsigned pull request is not found and reads nothing", func(t *testing.T) {
		body := f.pullRequestEvent(30, "open", "x", sha("a"), "acme/shop", "main")
		_, err := f.GitHubHookDeploy(ctx, f.src.ID, "pull_request", "sha256="+strings.Repeat("0", 64), []byte(body))
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestPreviewCap(t *testing.T) {
	f := newPreviewFixture(t)
	one := 1
	f.setSettings(t, func(u *PreviewSettingsUpdate) { u.MaxCount = &one })
	for i := 0; i < 2; i++ {
		if _, err := f.hook(t, "pull_request", f.pullRequestEvent(1, "open", "a", sha("a"), "acme/shop", "main")); err != nil {
			t.Fatal(err)
		}
		if _, err := f.hook(t, "pull_request", f.pullRequestEvent(2, "open", "b", sha("b"), "acme/shop", "main")); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(f.previews(t)); got != 1 {
		t.Fatalf("%d previews, want 1", got)
	}
	skipped := eventsOfKind(t, f.fixture, model.EventPreviewSkipped)
	if len(skipped) != 1 || skipped[0].Severity != model.Warning || !strings.Contains(skipped[0].Message, "#2") {
		t.Errorf("skipped events = %+v, want one for pull request 2", skipped)
	}
}

// The poll writes its failure where a member reads it, so a failure that is not GitHub's answer is named without its
// cause.
func TestPreviewPollKeepsACauseOutOfThePollError(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.gh.server.Close()
	f.pollPreviews(ctx)
	set, _ := f.PreviewSettings(ctx, f.actor, f.app.ID)
	if want := "github app: github could not be reached or its answer could not be read"; set.PollError != want {
		t.Errorf("poll_error = %q, want %q", set.PollError, want)
	}
}

func TestPreviewPoll(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	mine := func(n int, sha, branch string) string { return pullJSON(n, "open", branch, sha, "acme/shop", "main") }

	t.Run("a pull request no webhook announced is created and deployed", func(t *testing.T) {
		f.gh.set([]string{mine(5, sha("a"), "feat"), pullJSON(6, "open", "fork", sha("a"), "x/shop", "main")}, nil)
		f.pollPreviews(ctx)
		pvs := f.previews(t)
		if len(pvs) != 1 || pvs[0].Number != 5 {
			t.Fatalf("previews = %+v, want one for 5", pvs)
		}
		f.settledPreview(t, pvs[0], 1)
		set, _ := f.PreviewSettings(ctx, f.actor, f.app.ID)
		if set.PollError != "" || set.PolledAt.IsZero() {
			t.Errorf("settings = %+v", set)
		}
		f.pollPreviews(ctx)
		if got := len(f.previews(t)); got != 1 {
			t.Errorf("a second poll left %d previews", got)
		}
	})

	t.Run("the listing is read with the token, three pages at most", func(t *testing.T) {
		var tokenCalls, listCalls int
		for _, r := range f.gh.asked() {
			switch {
			case strings.HasPrefix(r, "POST "):
				tokenCalls++
			case strings.Contains(r, "/pulls?state=open&per_page=100"):
				listCalls++
			}
		}
		// A deploy mints a token of its own for the clone, so there are at least the polls' two.
		if tokenCalls < 2 || listCalls != 2 {
			t.Errorf("%d token calls and %d listings for two polls", tokenCalls, listCalls)
		}
	})

	t.Run("a pull request gone from the listing is removed only after a read says closed", func(t *testing.T) {
		f.gh.set(nil, map[int]string{5: pullJSON(5, "closed", "feat", sha("a"), "acme/shop", "main")})
		f.pollPreviews(ctx)
		pv := f.previews(t)[0]
		if pv.Status != model.PreviewRemoving || pv.RemovalReason != model.RemovalClosed {
			t.Errorf("preview = %+v", pv)
		}
		if got := f.gh.asked(); !strings.HasSuffix(got[len(got)-1], "/pulls/5") {
			t.Errorf("the last request was %q, want the single read", got[len(got)-1])
		}
	})

	t.Run("a failed listing removes nothing and says why without GitHub's words", func(t *testing.T) {
		f.hook(t, "pull_request", f.pullRequestEvent(7, "open", "seven", sha("7"), "acme/shop", "main"))
		f.gh.mu.Lock()
		f.gh.listStatus = http.StatusInternalServerError
		f.gh.mu.Unlock()
		f.pollPreviews(ctx)
		set, _ := f.PreviewSettings(ctx, f.actor, f.app.ID)
		if !strings.Contains(set.PollError, "500") || strings.Contains(set.PollError, "ghs_") ||
			strings.Contains(set.PollError, "GitHub wrote") {
			t.Errorf("poll_error = %q", set.PollError)
		}
		for _, pv := range f.previews(t) {
			if pv.Number == 7 && pv.Status != model.PreviewActive {
				t.Errorf("preview 7 = %+v", pv)
			}
		}
		f.gh.mu.Lock()
		f.gh.listStatus = 0
		f.gh.mu.Unlock()
	})

	t.Run("a failed single read removes nothing", func(t *testing.T) {
		f.gh.set(nil, nil)
		f.gh.mu.Lock()
		f.gh.singleStatus = http.StatusBadGateway
		f.gh.mu.Unlock()
		f.pollPreviews(ctx)
		for _, pv := range f.previews(t) {
			if pv.Number == 7 && pv.Status != model.PreviewActive {
				t.Errorf("preview 7 = %+v", pv)
			}
		}
		f.gh.mu.Lock()
		f.gh.singleStatus = 0
		f.gh.mu.Unlock()
	})

	t.Run("a 404 on the single read removes it", func(t *testing.T) {
		f.pollPreviews(ctx)
		for _, pv := range f.previews(t) {
			if pv.Number == 7 && pv.Status != model.PreviewRemoving {
				t.Errorf("preview 7 = %+v", pv)
			}
		}
	})

	t.Run("a listing cut at the third page removes nothing", func(t *testing.T) {
		f.hook(t, "pull_request", f.pullRequestEvent(8, "open", "eight", sha("8"), "acme/shop", "main"))
		var full []string
		for i := 0; i < 300; i++ {
			full = append(full, pullJSON(1000+i, "open", "b", sha("1"), "x/other", "main"))
		}
		f.gh.set(full, nil)
		before := len(f.gh.asked())
		f.pollPreviews(ctx)
		for _, r := range f.gh.asked()[before:] {
			if strings.Contains(r, "/pulls/") {
				t.Errorf("a single read %q was made from a cut listing", r)
			}
		}
		for _, pv := range f.previews(t) {
			if pv.Number == 8 && pv.Status != model.PreviewActive {
				t.Errorf("preview 8 = %+v", pv)
			}
		}
	})

	t.Run("a row of another repository is left alone by this listing", func(t *testing.T) {
		app := f.app
		app.Source = model.Source{"kind": "compose", "url": "https://github.com/acme/moved.git", "ref": "main"}
		if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
			t.Fatal(err)
		}
		f.gh.set(nil, nil)
		before := len(f.gh.asked())
		f.pollPreviews(ctx)
		for _, r := range f.gh.asked()[before:] {
			if strings.Contains(r, "/pulls/") {
				t.Errorf("a single read %q was made for a row of the old repository", r)
			}
		}
	})
}

func TestPreviewRemoval(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	if _, err := f.hook(t, "pull_request", f.pullRequestEvent(3, "open", "three", sha("3"), "acme/shop", "main")); err != nil {
		t.Fatal(err)
	}
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	f.setVariable(t, "TOKEN", "production-secret", true)
	project := "shop-" + model.PreviewEnvironment + "-" + pv.Name + "-" + pv.ApplicationID

	t.Run("the command carries five fields and nothing else", func(t *testing.T) {
		if _, err := f.RemovePreview(ctx, f.actor, pv.ID); err != nil {
			t.Fatal(err)
		}
		f.quiesce()
		cmds := f.removeCommands()
		if len(cmds) != 1 {
			t.Fatalf("%d remove commands, want 1", len(cmds))
		}
		d := cmds[0].Deploy
		want := model.DeploySpec{ApplicationID: pv.ApplicationID, ApplicationName: pv.Name, Project: "shop",
			Environment: model.PreviewEnvironment, Kind: model.KindCompose}
		if d == nil || d.ApplicationID != want.ApplicationID || d.ApplicationName != want.ApplicationName ||
			d.Project != want.Project || d.Environment != want.Environment || d.Kind != want.Kind {
			t.Errorf("spec = %+v, want %+v", d, want)
		}
		if len(d.Variables) != 0 || d.CloneURL != "" || d.DeployKey != "" || d.Registry != nil || d.Source.URL != "" {
			t.Errorf("the command carries more than five fields: %+v", d)
		}
		if cmds[0].Target != pv.Name {
			t.Errorf("target = %q", cmds[0].Target)
		}
	})

	t.Run("the row stays until a later report shows no container", func(t *testing.T) {
		got, _ := f.org.PreviewByID(ctx, pv.ID)
		if got.Status != model.PreviewRemoving || got.DownedAt == nil {
			t.Fatalf("preview = %+v, want removing with downed_at", got)
		}
		f.sweepPreviews(ctx) // no report since the answer
		if _, err := f.org.PreviewByID(ctx, pv.ID); err != nil {
			t.Fatalf("the row went without a report: %v", err)
		}
		still := container(project+"-web-1", containerRunning)
		still.Labels = map[string]string{composeProjectLabel: project}
		r := report()
		r.Containers = []model.Container{still}
		f.clock.advance(time.Minute)
		f.ingest(t, f.host, r)
		f.sweepPreviews(ctx)
		got, _ = f.org.PreviewByID(ctx, pv.ID)
		if got.DownedAt != nil || got.Status != model.PreviewRemoving || got.Attempts != 1 {
			t.Errorf("preview = %+v, want downed_at cleared and one attempt", got)
		}
		f.sweepPreviews(ctx)
		if len(f.removeCommands()) != 2 {
			t.Errorf("%d remove commands, want the command sent again", len(f.removeCommands()))
		}
	})

	t.Run("a report without the containers finishes it: row, application and what hangs off it", func(t *testing.T) {
		f.clock.advance(time.Minute)
		f.ingest(t, f.host, report())
		f.sweepPreviews(ctx)
		kept, err := f.org.PreviewByID(ctx, pv.ID)
		if err != nil || kept.Status != model.PreviewDismissed || kept.ApplicationID != "" {
			t.Errorf("kept = %+v, %v; want a dismissed row with no application", kept, err)
		}
		if _, err := f.org.ApplicationByID(ctx, pv.ApplicationID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplicationByID = %v, want ErrNotFound", err)
		}
		removed := eventsOfKind(t, f.fixture, model.EventPreviewRemoved)
		if len(removed) != 1 || removed[0].Subject != pv.Name || !strings.Contains(removed[0].Message, "dismissed") {
			t.Errorf("preview_removed events = %+v", removed)
		}
	})
}

func TestPreviewRemovalFailureIsRetried(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.hook(t, "pull_request", f.pullRequestEvent(4, "open", "four", sha("4"), "acme/shop", "main"))
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	f.agent.mu.Lock()
	f.agent.fail = "docker said no"
	f.agent.mu.Unlock()
	if _, err := f.RemovePreview(ctx, f.actor, pv.ID); err != nil {
		t.Fatal(err)
	}
	f.quiesce()
	got, _ := f.org.PreviewByID(ctx, pv.ID)
	if got.Status != model.PreviewRemoving || got.Attempts != 1 || got.LastError != "docker said no" || got.ClaimedAt != nil {
		t.Fatalf("preview = %+v, want removing, one attempt, the host's words on the row and no claim", got)
	}
	failed := eventsOfKind(t, f.fixture, model.EventPreviewRemovalFailed)
	if len(failed) != 1 || strings.Contains(failed[0].Message, "docker said no") {
		t.Errorf("preview_removal_failed events = %+v, want one that does not repeat the host's error", failed)
	}
	f.agent.mu.Lock()
	f.agent.fail = ""
	f.agent.mu.Unlock()
	f.sweepPreviews(ctx)
	if got, _ := f.org.PreviewByID(ctx, pv.ID); got.DownedAt == nil {
		t.Errorf("the next sweep did not send it again: %+v", got)
	}
}

func TestPreviewDeployOfARemovingPreviewFails(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.hook(t, "pull_request", f.pullRequestEvent(5, "open", "five", sha("5"), "acme/shop", "main"))
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	if _, err := f.org.MarkPreviewRemoving(ctx, pv.ID, model.RemovalClosed); err != nil {
		t.Fatal(err)
	}
	app, _ := f.org.ApplicationByID(ctx, pv.ApplicationID)
	if _, err := f.Deploy(ctx, f.actor, app, "", ""); err != nil {
		t.Fatal(err)
	}
	rows := f.settledPreview(t, pv, 2)
	var failed model.Deployment
	for _, d := range rows {
		if d.Status == model.DeploymentFailed {
			failed, _ = f.Deployment(ctx, f.actor, d.ID)
		}
	}
	if !strings.Contains(failed.Log, "the preview is being removed") {
		t.Errorf("failed deployment log = %q", failed.Log)
	}
	deploys := 0
	for _, c := range f.agent.commands() {
		if c.Kind == model.DeployApplication {
			deploys++
		}
	}
	if deploys != 1 {
		t.Errorf("the host got %d deploy commands, want only the first", deploys)
	}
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
	f.hook(t, "pull_request", f.pullRequestEvent(6, "open", "six", sha("6"), "acme/shop", "main"))
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	var got map[string]string
	for _, c := range f.agent.commands() {
		if c.Kind == model.DeployApplication && c.Deploy.ApplicationID == pv.ApplicationID {
			got = c.Deploy.Variables
		}
	}
	if got["PREVIEW_ONLY"] != "e" || got["ORG_SECRET"] != "" || got["PROJECT_SECRET"] != "" {
		t.Errorf("a preview's variables = %v, want the preview environment's alone", got)
	}
	base := f.agent.commands()[0].Deploy
	_ = base
	resolved, err := f.resolveVariables(ctx, f.org, f.app)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, v := range resolved {
		names[v.Name] = true
	}
	if !names["ORG_SECRET"] || !names["PROJECT_SECRET"] {
		t.Errorf("the base application's variables lost their scopes: %v", names)
	}
}

func TestPreviewAddress(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.hook(t, "pull_request", f.pullRequestEvent(9, "open", "nine", sha("9"), "acme/shop", "main"))
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	domains, err := f.org.Domains(ctx, pv.ApplicationID)
	if err != nil || len(domains) != 1 || !strings.HasSuffix(domains[0].Domain, ".preview.example.test") {
		t.Fatalf("domains = %+v, %v", domains, err)
	}
	if got := f.previews(t)[0].URL; got != "https://"+domains[0].Domain {
		t.Errorf("url = %q", got)
	}

	t.Run("an address another application holds is not taken, and its row is left as it was", func(t *testing.T) {
		other, err := f.AddApplication(ctx, f.actor, model.Application{
			ProjectID: f.app.ProjectID, EnvironmentID: f.app.EnvironmentID, Name: "squatter", Kind: model.KindCompose,
			Hosts: []string{f.host.ID}})
		if err != nil {
			t.Fatal(err)
		}
		name := model.InstantLabel("storefront-pr-10", model.PreviewEnvironment) + ".preview.example.test"
		held, err := f.org.SetDomain(ctx, model.Domain{ApplicationID: other.ID, HostID: f.host.ID, Domain: name,
			Service: "web", Port: 8080, TLS: true})
		if err != nil {
			t.Fatal(err)
		}
		f.hook(t, "pull_request", f.pullRequestEvent(10, "open", "ten", sha("a"), "acme/shop", "main"))
		var second model.Preview
		for _, p := range f.previews(t) {
			if p.Number == 10 {
				second = p
			}
		}
		f.settledPreview(t, second, 1)
		after, err := f.org.DomainByID(ctx, held.ID)
		if err != nil || after.ApplicationID != other.ID || after.Port != 8080 || after.Service != "web" {
			t.Errorf("the other application's address = %+v, %v; want it untouched", after, err)
		}
		if own, _ := f.org.Domains(ctx, second.ApplicationID); len(own) != 0 {
			t.Errorf("the preview took %+v", own)
		}
		got, _ := f.Preview(ctx, f.actor, second.ID)
		if got.LastError != ErrPreviewAddress.Error() || got.URL != "" {
			t.Errorf("preview = %+v, want last_error %q and no address", got, ErrPreviewAddress)
		}
	})

	t.Run("it proxies to the base's primary domain's service and port", func(t *testing.T) {
		if _, err := f.org.SetDomain(ctx, model.Domain{ApplicationID: f.app.ID, HostID: f.host.ID,
			Domain: "shop.example.test", Service: "frontend", Port: 3000, Primary: true, TLS: true}); err != nil {
			t.Fatal(err)
		}
		f.hook(t, "pull_request", f.pullRequestEvent(13, "open", "thirteen", sha("c"), "acme/shop", "main"))
		var third model.Preview
		for _, p := range f.previews(t) {
			if p.Number == 13 {
				third = p
			}
		}
		f.settledPreview(t, third, 1)
		own, _ := f.org.Domains(ctx, third.ApplicationID)
		if len(own) != 1 || own[0].Service != "frontend" || own[0].Port != 3000 {
			t.Errorf("domains = %+v, want the base's service and port", own)
		}
	})
}

func TestTunnelIsRefusedOnAPreviewHost(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	host, err := f.org.HostByID(ctx, f.host.ID)
	if err != nil {
		t.Fatal(err)
	}
	cred := model.TunnelCredential{Provider: model.CloudflareTunnel}
	t.Run("while the settings name it", func(t *testing.T) {
		if _, err := f.AttachTunnel(ctx, f.actor, host, cred); !errors.Is(err, ErrHostHasPreviews) {
			t.Errorf("AttachTunnel = %v, want ErrHostHasPreviews", err)
		}
		if _, err := f.AttachRelay(ctx, f.actor, host, f.addHost(t, "relay")); !errors.Is(err, ErrHostHasPreviews) {
			t.Errorf("AttachRelay = %v, want ErrHostHasPreviews", err)
		}
	})
	t.Run("while a preview is on it, whatever the settings say", func(t *testing.T) {
		f.hook(t, "pull_request", f.pullRequestEvent(11, "open", "eleven", sha("b"), "acme/shop", "main"))
		no := false
		f.setSettings(t, func(u *PreviewSettingsUpdate) { u.Enabled = &no })
		if _, err := f.AttachTunnel(ctx, f.actor, host, cred); !errors.Is(err, ErrHostHasPreviews) {
			t.Errorf("AttachTunnel = %v, want ErrHostHasPreviews", err)
		}
	})
}

func TestPreviewRefusesHostileInput(t *testing.T) {
	f := newPreviewFixture(t)
	for _, tc := range []struct {
		name, branch, sha string
	}{
		{"a branch that is a flag", "--upload-pack=touch /tmp/x", sha("a")},
		{"a branch that climbs", "a/../../b", sha("a")},
		{"a branch with a newline", "a\nb", sha("a")},
		{"a branch with a space and a quote", "a 'b", sha("a")},
		{"a branch with a semicolon", "a;b", sha("a")},
		{"a branch with a command substitution", "$(x)", sha("a")},
		{"a commit that is a ref and a command", "ok", "HEAD;x"},
		{"an abbreviated commit", "ok", "abcdef1"},
		{"a commit that is not hex", "ok", strings.Repeat("z", 40)},
		{"a commit that is too long", "ok", strings.Repeat("a", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(f.agent.commands())
			rows, err := f.hook(t, "pull_request", f.pullRequestEvent(40, "open", tc.branch, tc.sha, "acme/shop", "main"))
			if err != nil || len(rows) != 0 {
				t.Errorf("hook = %v, %v", rows, err)
			}
			if got := len(f.previews(t)); got != 0 {
				t.Errorf("%d previews were written", got)
			}
			if got := len(f.agent.commands()); got != before {
				t.Errorf("%d commands were sent", got-before)
			}
		})
	}
	t.Run("a repository name with a slash too many", func(t *testing.T) {
		before := len(f.agent.commands())
		body := `{"action":"opened","repository":{"full_name":"acme/shop/extra"},"pull_request":` +
			pullJSON(41, "open", "ok", sha("a"), "acme/shop/extra", "main") + `}`
		rows, err := f.hook(t, "pull_request", body)
		if err != nil || len(rows) != 0 || len(f.previews(t)) != 0 || len(f.agent.commands()) != before {
			t.Errorf("rows %v, err %v, previews %d, commands %d", rows, err, len(f.previews(t)), len(f.agent.commands())-before)
		}
	})
	t.Run("the poll and the manual request refuse the same strings", func(t *testing.T) {
		before := len(f.agent.commands())
		f.gh.set([]string{pullJSON(42, "open", "$(x)", sha("a"), "acme/shop", "main"),
			pullJSON(43, "open", "ok", "HEAD;x", "acme/shop", "main")}, nil)
		f.pollPreviews(context.Background())
		for _, branch := range []string{"--upload-pack=x", "a;b", "$(x)", "a\nb"} {
			_, err := f.CreatePreview(context.Background(), f.actor, PreviewRequest{
				ApplicationID: f.app.ID, Branch: branch, Label: "ok"})
			if !errors.Is(err, ErrPreviewRef) {
				t.Errorf("branch %q: err = %v, want ErrPreviewRef", branch, err)
			}
		}
		if got := len(f.previews(t)); got != 0 || len(f.agent.commands()) != before {
			t.Errorf("%d previews written, %d commands sent", got, len(f.agent.commands())-before)
		}
	})
	t.Run("a label that is not allowed", func(t *testing.T) {
		for _, label := range []string{"../x", "$(x)", "Feature_X", "pr-7", "-a", "a b", "a;b", strings.Repeat("a", 21), ""} {
			_, err := f.CreatePreview(context.Background(), f.actor, PreviewRequest{
				ApplicationID: f.app.ID, Branch: "feature", Label: label})
			if !errors.Is(err, ErrPreviewName) {
				t.Errorf("label %q: err = %v, want ErrPreviewName", label, err)
			}
		}
		if got := len(f.previews(t)); got != 0 {
			t.Errorf("%d previews were written", got)
		}
	})
}

func TestCreateAndRemovePreviewByHand(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)

	t.Run("a branch preview is created and deployed", func(t *testing.T) {
		pv, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/login", Label: "login"})
		if err != nil || pv.Name != "storefront-login" || pv.Kind != model.PreviewBranch || pv.Ref != "feature/login" {
			t.Fatalf("CreatePreview = %+v, %v", pv, err)
		}
		rows := f.settledPreview(t, pv, 1)
		if rows[0].Ref != "feature/login" {
			t.Errorf("deploy ref = %q", rows[0].Ref)
		}
	})

	t.Run("the same label and branch again is the same preview, another branch is refused", func(t *testing.T) {
		again, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/login", Label: "login"})
		if err != nil || again.Name != "storefront-login" {
			t.Errorf("same branch: %+v, %v", again, err)
		}
		_, err = f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/other", Label: "login"})
		if !errors.Is(err, ErrPreviewLabelTaken) || !IsPreviewConflict(err) {
			t.Errorf("another branch: err = %v, want ErrPreviewLabelTaken, a conflict", err)
		}
		for _, pv := range f.previews(t) {
			if pv.Label == "login" && pv.Ref != "feature/login" {
				t.Errorf("preview %+v was changed", pv)
			}
		}
	})

	t.Run("a request must name one of the two", func(t *testing.T) {
		for _, req := range []PreviewRequest{
			{ApplicationID: f.app.ID},
			{ApplicationID: f.app.ID, PullRequest: 3, Branch: "x", Label: "x"},
		} {
			if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewRequest) {
				t.Errorf("%+v: err = %v, want ErrPreviewRequest", req, err)
			}
		}
	})

	t.Run("a viewer asks and nothing is written or queued", func(t *testing.T) {
		before := len(f.previews(t))
		viewer := model.Principal{OrgID: f.orgID, Role: model.RoleViewer,
			Reach: model.ReachProjects(map[string]model.Role{f.app.ProjectID: model.RoleViewer})}
		_, err := f.CreatePreview(ctx, viewer, PreviewRequest{ApplicationID: f.app.ID, Branch: "x", Label: "viewer"})
		if !errors.Is(err, ErrForbidden) || len(f.previews(t)) != before {
			t.Errorf("err = %v, previews %d -> %d", err, before, len(f.previews(t)))
		}
	})

	t.Run("a pull request is read from GitHub and reconciled", func(t *testing.T) {
		f.gh.set(nil, map[int]string{14: pullJSON(14, "open", "fourteen", sha("e"), "acme/shop", "main"),
			15: pullJSON(15, "closed", "x", sha("e"), "acme/shop", "main"),
			16: pullJSON(16, "open", "x", sha("e"), "x/fork", "main")})
		pv, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, PullRequest: 14})
		if err != nil || pv.Name != "storefront-pr-14" {
			t.Fatalf("CreatePreview = %+v, %v", pv, err)
		}
		if _, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, PullRequest: 15}); !errors.Is(err, ErrPreviewClosed) {
			t.Errorf("closed: err = %v", err)
		}
		if _, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, PullRequest: 16}); !errors.Is(err, ErrPreviewFork) {
			t.Errorf("fork: err = %v", err)
		}
	})

	t.Run("a removal of a dismissed pull request keeps its row so it is not created again", func(t *testing.T) {
		var pv model.Preview
		for _, p := range f.previews(t) {
			if p.Number == 14 {
				pv = p
			}
		}
		f.settledPreview(t, pv, 1)
		if _, err := f.RemovePreview(ctx, f.actor, pv.ID); err != nil {
			t.Fatal(err)
		}
		f.quiesce()
		f.clock.advance(time.Minute)
		f.ingest(t, f.host, report())
		f.sweepPreviews(ctx)
		kept, err := f.org.PreviewByID(ctx, pv.ID)
		if err != nil || kept.Status != model.PreviewDismissed || kept.ApplicationID != "" {
			t.Fatalf("kept = %+v, %v", kept, err)
		}
		deploys := func() (n int) {
			for _, c := range f.agent.commands() {
				if c.Kind == model.DeployApplication {
					n++
				}
			}
			return n
		}
		before := deploys()
		queued, err := f.hook(t, "pull_request", f.pullRequestEvent(14, "open", "fourteen", sha("e"), "acme/shop", "main"))
		if err != nil {
			t.Fatal(err)
		}
		if got := deploys(); got != before || len(queued) != 0 {
			t.Errorf("a dismissed pull request was deployed again")
		}
		if _, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, PullRequest: 14}); err != nil {
			t.Errorf("asking again by hand = %v", err)
		}
	})
}

func TestPreviewsExpireAndDisableRemoves(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.hook(t, "pull_request", f.pullRequestEvent(50, "open", "old", sha("5"), "acme/shop", "main"))
	for _, pv := range f.previews(t) {
		f.settledPreview(t, pv, 1)
	}
	f.clock.advance(13 * 24 * time.Hour)
	f.expirePreviews(ctx)
	if pv := f.previews(t)[0]; pv.Status != model.PreviewActive {
		t.Fatalf("a preview deployed 13 days ago is %s at 14", pv.Status)
	}
	f.clock.advance(2 * 24 * time.Hour)
	f.expirePreviews(ctx)
	if pv := f.previews(t)[0]; pv.Status != model.PreviewRemoving || pv.RemovalReason != model.RemovalExpired {
		t.Errorf("preview = %+v, want removing for age", pv)
	}
	f.sweepPreviews(ctx)
	f.clock.advance(time.Minute)
	f.ingest(t, f.host, report())
	f.sweepPreviews(ctx)
	if pv := f.previews(t)[0]; pv.Status != model.PreviewExpired || pv.ApplicationID != "" {
		t.Errorf("preview = %+v, want a kept expired row", pv)
	}
	deploys := func() (n int) {
		for _, c := range f.agent.commands() {
			if c.Kind == model.DeployApplication {
				n++
			}
		}
		return n
	}
	before := deploys()
	f.hook(t, "pull_request", f.pullRequestEvent(50, "open", "old", sha("5"), "acme/shop", "main"))
	if deploys() != before {
		t.Error("an expired pull request was deployed again with the same head")
	}
	rows, _ := f.hook(t, "pull_request", f.pullRequestEvent(50, "open", "old", sha("6"), "acme/shop", "main"))
	if len(rows) != 1 {
		t.Errorf("a new commit on an expired pull request queued %d deploys, want 1", len(rows))
	}

	t.Run("disabling marks the active ones removing and deletes the kept rows", func(t *testing.T) {
		f.hook(t, "pull_request", f.pullRequestEvent(52, "open", "other", sha("7"), "acme/shop", "main"))
		no := false
		f.setSettings(t, func(u *PreviewSettingsUpdate) { u.Enabled = &no })
		f.quiesce()
		for _, pv := range f.previews(t) {
			if pv.Status != model.PreviewRemoving || pv.RemovalReason != model.RemovalDisabled {
				t.Errorf("preview = %+v, want removing for disabled", pv)
			}
		}
	})
}

func TestPreviewRemovedQuietsAlerts(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	f.withAlertsOn(t)
	f.hook(t, "pull_request", f.pullRequestEvent(60, "open", "sixty", sha("6"), "acme/shop", "main"))
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	project := "shop-" + model.PreviewEnvironment + "-" + pv.Name + "-" + pv.ApplicationID
	c := container(project+"-web-1", containerRunning)
	c.Labels = map[string]string{composeProjectLabel: project}
	r := report()
	r.Containers = []model.Container{c}
	f.ingest(t, f.host, r)

	t.Run("a running preview that vanishes without a removal raises an alert", func(t *testing.T) {
		gone := report()
		f.ingest(t, f.host, gone)
		if got := len(eventsOfKind(t, f.fixture, model.EventContainerExited)); got != 1 {
			t.Fatalf("%d container_exited events, want 1 for a stack that left unasked", got)
		}
		f.ingest(t, f.host, r)
	})

	t.Run("a removing preview's containers raise nothing, and the finish resolves what was open", func(t *testing.T) {
		if _, err := f.org.MarkPreviewRemoving(ctx, pv.ID, model.RemovalClosed); err != nil {
			t.Fatal(err)
		}
		before := len(eventsOfKind(t, f.fixture, model.EventContainerExited))
		f.ingest(t, f.host, report())
		if after := len(eventsOfKind(t, f.fixture, model.EventContainerExited)); after != before {
			t.Errorf("a removing preview raised %d alerts", after-before)
		}
		f.sweepPreviews(ctx)
		f.clock.advance(time.Minute)
		f.ingest(t, f.host, report())
		f.sweepPreviews(ctx)
		for _, a := range openAlertsOfProject(t, f, project) {
			t.Errorf("alert %s %s is still open after the finish", a.Kind, a.Subject)
		}
		after := len(eventsOfKind(t, f.fixture, model.EventContainerExited))
		f.ingest(t, f.host, r)
		f.ingest(t, f.host, report())
		if again := len(eventsOfKind(t, f.fixture, model.EventContainerExited)); again != after {
			t.Errorf("a report after the finish raised %d alerts", again-after)
		}
	})
}

func openAlertsOfProject(t *testing.T, f *previewFixture, project string) []store.Alert {
	t.Helper()
	alerts, err := f.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Alert
	for _, a := range alerts {
		if strings.HasPrefix(a.Subject, project) {
			out = append(out, a)
		}
	}
	return out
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

// quiesce waits for the removal sweep a request started to return, so that a test's own sweep never races it for a
// claim.
func (f *previewFixture) quiesce() {
	<-f.previewSweeping
	f.previewSweeping <- struct{}{}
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
	f.hook(t, "pull_request", f.pullRequestEvent(70, "open", "seventy", sha("7"), "acme/shop", "main"))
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

// TestPreviewLeaksNoSecret runs a webhook, a poll and a removal with a sentinel installation token and a sentinel
// variable, and looks for them where nothing may hold them: events, previews, log lines, and every command but the
// deploy's own clone url and variables.
func TestPreviewLeaksNoSecret(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	logs := &syncBuffer{}
	f.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	const token = "ghs_minted" // what githubFake answers the token exchange with
	const secretValue = "sentinel-variable-value-7f3a"
	env, err := f.org.EnvironmentByName(ctx, f.app.ProjectID, model.PreviewEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.org.SetVariable(ctx, model.Variable{Scope: model.EnvironmentScope, ScopeID: env.ID,
		Name: "API_KEY", Value: secretValue, Secret: true}); err != nil {
		t.Fatalf("SetVariable: %v", err)
	}

	if _, err := f.hook(t, "pull_request", f.pullRequestEvent(60, "open", "hooked", sha("a"), "acme/shop", "main")); err != nil {
		t.Fatal(err)
	}
	f.gh.set([]string{pullJSON(61, "open", "polled", sha("b"), "acme/shop", "main")},
		map[int]string{61: pullJSON(61, "open", "polled", sha("b"), "acme/shop", "main")})
	f.pollPreviews(ctx)
	for _, pv := range f.previews(t) {
		f.settledPreview(t, pv, 1)
	}
	f.gh.set(nil, map[int]string{61: pullJSON(61, "closed", "polled", sha("b"), "acme/shop", "main")})
	f.pollPreviews(ctx)
	if _, err := f.hook(t, "pull_request", f.pullRequestEvent(60, "closed", "hooked", sha("a"), "acme/shop", "main")); err != nil {
		t.Fatal(err)
	}
	f.quiesce()
	f.sweepPreviews(ctx)
	f.quiesce()
	if got := len(f.removeCommands()); got != 2 {
		t.Fatalf("%d remove commands were sent, want 2", got)
	}

	holds := func(where, text string) {
		t.Helper()
		for _, secret := range []string{token, secretValue} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds %q", where, secret)
			}
		}
	}
	events, err := f.org.Events(ctx, store.EventFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 {
		t.Fatal("no events were written")
	}
	for _, e := range events {
		raw, _ := json.Marshal(e)
		holds("event "+e.Kind, string(raw))
	}
	rows, err := f.org.Previews(ctx, store.PreviewFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, pv := range rows {
		raw, _ := json.Marshal(pv)
		holds("preview "+pv.Name, string(raw))
	}
	holds("the log", logs.String())
	var cloned, variables int
	for _, cmd := range f.agent.commands() {
		c := cmd
		if c.Deploy != nil {
			d := *c.Deploy
			if strings.Contains(d.CloneURL, token) {
				cloned++
			}
			if c.Kind == model.DeployApplication && d.Variables["API_KEY"] == secretValue {
				variables++
			}
			d.CloneURL = ""
			if c.Kind == model.DeployApplication {
				d.Variables = nil
			}
			c.Deploy = &d
		}
		raw, _ := json.Marshal(c)
		holds("a "+string(cmd.Kind)+" command", string(raw))
	}
	if cloned == 0 || variables == 0 {
		t.Errorf("the deploys carried the token %d times and the variable %d times, want both at least once", cloned, variables)
	}
}

func TestClosedPullRequestWritesAnActionEvent(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		number int
		actor  string
		close  func(t *testing.T, f *previewFixture, number int)
	}{
		{"the webhook", 70, HookActor, func(t *testing.T, f *previewFixture, number int) {
			if _, err := f.hook(t, "pull_request",
				f.pullRequestEvent(number, "closed", "seventy", sha("7"), "acme/shop", "main")); err != nil {
				t.Fatal(err)
			}
		}},
		{"the poll", 71, PreviewActor, func(t *testing.T, f *previewFixture, number int) {
			f.gh.set(nil, map[int]string{number: pullJSON(number, "closed", "seventy", sha("7"), "acme/shop", "main")})
			f.pollPreviews(ctx)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreviewFixture(t)
			if _, err := f.hook(t, "pull_request",
				f.pullRequestEvent(tc.number, "open", "seventy", sha("7"), "acme/shop", "main")); err != nil {
				t.Fatal(err)
			}
			pv := f.previews(t)[0]
			tc.close(t, f, tc.number)
			if got := f.previews(t)[0]; got.Status != model.PreviewRemoving {
				t.Fatalf("preview = %+v, want removing", got)
			}
			want := fmt.Sprintf("preview %s of storefront removal requested by %s: pull request closed", pv.Name, tc.actor)
			var found int
			for _, e := range eventsOfKind(t, f.fixture, model.EventAction) {
				if e.Message == want && e.Actor == tc.actor && e.Subject == pv.Name {
					found++
				}
			}
			if found != 1 {
				t.Errorf("%d action events say %q, want 1", found, want)
			}
		})
	}
}

func TestPreviewSettingsEventSurvivesAFailedFollowUp(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	if _, err := f.hook(t, "pull_request", f.pullRequestEvent(72, "open", "t", sha("7"), "acme/shop", "main")); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, f.st, `CREATE FUNCTION refuse_removing() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'removing refused'; END $$;
		CREATE TRIGGER refuse_removing BEFORE UPDATE ON previews FOR EACH ROW WHEN (NEW.status = 'removing')
		EXECUTE FUNCTION refuse_removing()`)
	want := "preview settings of " + f.app.Name + " changed by " + f.actor.Actor()
	count := func() (n int) {
		for _, e := range eventsOfKind(t, f.fixture, model.EventAction) {
			if e.Message == want {
				n++
			}
		}
		return n
	}
	before := count()
	no := false
	if _, err := f.SetPreviewSettings(ctx, f.actor, f.app.ID, PreviewSettingsUpdate{Enabled: &no}); err == nil {
		t.Fatal("SetPreviewSettings succeeded with the follow-up refused")
	}
	if got, err := f.PreviewSettings(ctx, f.actor, f.app.ID); err != nil || got.Enabled {
		t.Fatalf("settings = %+v, %v; want them saved off", got, err)
	}
	if got := count() - before; got != 1 {
		t.Errorf("%d new action events say %q, want 1: the settings were saved", got, want)
	}
	storetest.Exec(t, f.st, `DROP TRIGGER refuse_removing ON previews`)
	if _, err := f.SetPreviewSettings(ctx, f.actor, f.app.ID, PreviewSettingsUpdate{Enabled: &no}); err != nil {
		t.Fatalf("the retried disable: %v", err)
	}
	if got := f.previews(t)[0]; got.Status != model.PreviewRemoving {
		t.Errorf("preview = %+v after the retried disable, want removing", got)
	}
}

func TestClosedPullRequestEventSurvivesACancelledRequest(t *testing.T) {
	f := newPreviewFixture(t)
	if _, err := f.hook(t, "pull_request", f.pullRequestEvent(76, "open", "t", sha("a"), "acme/shop", "main")); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, f.st, `CREATE FUNCTION hold_event() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN PERFORM pg_sleep(1); RETURN NEW; END $$;
		CREATE TRIGGER hold_event BEFORE INSERT ON events FOR EACH ROW EXECUTE FUNCTION hold_event()`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		for range 400 {
			if f.previews(t)[0].Status == model.PreviewRemoving {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	body := f.pullRequestEvent(76, "closed", "t", sha("a"), "acme/shop", "main")
	_, _ = f.GitHubHookDeploy(ctx, f.src.ID, "pull_request", signBody(f.secret, []byte(body)), []byte(body))
	<-cancelled
	if ctx.Err() == nil {
		t.Fatal("the request was never cancelled")
	}
	want := fmt.Sprintf("preview %s of storefront removal requested by %s: pull request closed",
		f.previews(t)[0].Name, HookActor)
	for range 100 {
		for _, e := range eventsOfKind(t, f.fixture, model.EventAction) {
			if e.Message == want {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("no action event says %q: the request left after the removal was committed", want)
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

// finishedPreviewStack is a preview whose stack the host reports, taken to the step before its removal ends: the
// command has been answered and a report newer than the answer is next.
type finishedPreviewStack struct {
	pv      model.Preview
	project string
	running model.Report
}

func (f *previewFixture) removingStack(t *testing.T, number int) finishedPreviewStack {
	t.Helper()
	ctx := context.Background()
	f.withAlertsOn(t)
	opened := f.pullRequestEvent(number, "open", fmt.Sprintf("b%d", number), sha("6"), "acme/shop", "main")
	if _, err := f.hook(t, "pull_request", opened); err != nil {
		t.Fatal(err)
	}
	var pv model.Preview
	for _, p := range f.previews(t) {
		if p.Number == number {
			pv = p
		}
	}
	f.settledPreview(t, pv, 1)
	project := "shop-" + model.PreviewEnvironment + "-" + pv.Name + "-" + pv.ApplicationID
	c := container(project+"-web-1", containerRunning)
	c.Labels = map[string]string{composeProjectLabel: project}
	r := report()
	r.Containers = []model.Container{c}
	f.ingest(t, f.host, r)
	if _, err := f.org.MarkPreviewRemoving(ctx, pv.ID, model.RemovalClosed); err != nil {
		t.Fatal(err)
	}
	f.sweepPreviews(ctx)
	f.clock.advance(time.Minute)
	return finishedPreviewStack{pv: pv, project: project, running: r}
}

func (f *previewFixture) finishRemoval(t *testing.T) {
	t.Helper()
	f.ingest(t, f.host, report())
	f.sweepPreviews(context.Background())
}

func (f *previewFixture) alertsRaised(t *testing.T) int {
	t.Helper()
	return len(eventsOfKind(t, f.fixture, model.EventContainerExited)) +
		len(eventsOfKind(t, f.fixture, model.EventStackDegraded))
}

func TestAReportInFlightAtTheFinishRaisesNothing(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	s := f.removingStack(t, 61)
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.beforeRemovalEnd = func(side string) {
		if side != "ingest" {
			return
		}
		once.Do(func() {
			close(reached)
			<-release
		})
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.Ingest(ctx, f.host, report())
	}()
	<-reached // the snapshot is replaced; the ingest has not yet asked
	f.sweepPreviews(ctx)
	if _, err := f.org.ApplicationByID(ctx, s.pv.ApplicationID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the removal did not finish under the held ingest: %v", err)
	}
	close(release)
	<-done
	if got := f.alertsRaised(t); got != 0 {
		t.Errorf("%d alert events for a stack the hub removed", got)
	}
	for _, a := range openAlertsOfProject(t, f, s.project) {
		t.Errorf("alert %s %s is open", a.Kind, a.Subject)
	}
}

func TestFinishedRemovalIsRememberedPerHostAndForTenMinutes(t *testing.T) {
	f := newPreviewFixture(t)
	other := f.online(t, "web-2")
	s := f.removingStack(t, 62)
	f.finishRemoval(t)
	vanish := func(host model.Host) {
		f.ingest(t, host, s.running)
		f.ingest(t, host, report())
	}
	for _, tc := range []struct {
		name    string
		advance time.Duration
		host    func() model.Host
		want    int
	}{
		{"the same application on the same host inside the window", 9 * time.Minute, func() model.Host { return f.host }, 0},
		{"the same application id on another host", 0, func() model.Host { return other }, 2},
		{"the same application on the same host past the window", 2 * time.Minute, func() model.Host { return f.host }, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.clock.advance(tc.advance)
			before := f.alertsRaised(t)
			vanish(tc.host())
			if got := f.alertsRaised(t) - before; got != tc.want {
				t.Errorf("%d alert events, want %d", got, tc.want)
			}
		})
	}
}

func TestAFreshServiceRaisesNothingAfterAFinishedRemoval(t *testing.T) {
	f := newPreviewFixture(t)
	f.removingStack(t, 63)
	f.finishRemoval(t)
	fresh := New(f.st, Config{Clock: f.clock.Now}, f.events)
	fresh.handler = f.Service.handler
	before := f.alertsRaised(t)
	if _, err := fresh.Ingest(context.Background(), f.host, report()); err != nil {
		t.Fatal(err)
	}
	if got := f.alertsRaised(t) - before; got != 0 {
		t.Errorf("a fresh service raised %d alert events on a clean report", got)
	}
}

// refuseDeploys makes every insert into deployments fail after holding it for delay (a Postgres interval seconds
// expression), long enough for a test to cancel the request that is waiting on it.
func refuseDeploys(t *testing.T, f *previewFixture, delay string) {
	t.Helper()
	storetest.Exec(t, f.st, `CREATE FUNCTION refuse_deploy() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN PERFORM pg_sleep(`+delay+`); RAISE EXCEPTION 'deploy refused'; END $$;
		CREATE TRIGGER refuse_deploy BEFORE INSERT ON deployments FOR EACH ROW EXECUTE FUNCTION refuse_deploy()`)
}

func allowDeploys(t *testing.T, f *previewFixture) {
	t.Helper()
	storetest.Exec(t, f.st, `DROP TRIGGER refuse_deploy ON deployments`)
}

func TestFirstDeployThatCannotBeQueuedStaysOwed(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		manual bool
		create func(t *testing.T, f *previewFixture) error
	}{
		{"a webhook opening a pull request", false, func(t *testing.T, f *previewFixture) error {
			_, err := f.hook(t, "pull_request", f.pullRequestEvent(74, "open", "t", sha("a"), "acme/shop", "main"))
			return err
		}},
		{"a manual request for a pull request", true, func(t *testing.T, f *previewFixture) error {
			f.gh.set(nil, map[int]string{74: pullJSON(74, "open", "t", sha("a"), "acme/shop", "main")})
			_, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, PullRequest: 74})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreviewFixture(t)
			refuseDeploys(t, f, "0")
			err := tc.create(t, f)
			if tc.manual != errors.Is(err, ErrPreviewDeploy) {
				t.Fatalf("err = %v, want ErrPreviewDeploy exactly for a manual request", err)
			}
			pvs := f.previews(t)
			if len(pvs) != 1 || pvs[0].Status != model.PreviewActive || pvs[0].Commit != sha("a") ||
				pvs[0].ClaimedAt == nil {
				t.Fatalf("previews = %+v, want one active preview at its head with the deploy owed", pvs)
			}
			allowDeploys(t, f)
			f.clock.advance(2 * time.Minute)
			f.sweepPreviews(ctx)
			f.settledPreview(t, pvs[0], 1)
			if pv := f.previews(t)[0]; pv.ClaimedAt != nil || pv.Commit != sha("a") {
				t.Errorf("preview = %+v, want the head deployed and nothing owed", pv)
			}
		})
	}

	t.Run("a manual request for a pull request is tried again by the next manual request", func(t *testing.T) {
		f := newPreviewFixture(t)
		f.gh.set(nil, map[int]string{74: pullJSON(74, "open", "t", sha("a"), "acme/shop", "main")})
		req := PreviewRequest{ApplicationID: f.app.ID, PullRequest: 74}
		refuseDeploys(t, f, "0")
		if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
			t.Fatalf("first request err = %v, want ErrPreviewDeploy", err)
		}
		allowDeploys(t, f)
		if _, err := f.CreatePreview(ctx, f.actor, req); err != nil {
			t.Fatalf("retry err = %v", err)
		}
		if got := f.deploymentsOf(t, f.previews(t)[0]); got != 1 {
			t.Errorf("%d deployments after the retry, want 1", got)
		}
	})

	t.Run("a manual branch preview answers the error and is created", func(t *testing.T) {
		f := newPreviewFixture(t)
		refuseDeploys(t, f, "0")
		_, err := f.CreatePreview(ctx, f.actor, PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"})
		if !errors.Is(err, ErrPreviewDeploy) {
			t.Errorf("err = %v, want ErrPreviewDeploy", err)
		}
		if pvs := f.previews(t); len(pvs) != 1 || pvs[0].Label != "x" || pvs[0].ClaimedAt == nil {
			t.Errorf("previews = %+v, want the branch preview kept with its deploy owed", pvs)
		}
	})
}

func (f *previewFixture) deploymentsOf(t *testing.T, pv model.Preview) int {
	t.Helper()
	rows, err := f.st.Org(pv.OrgID).ListDeployments(context.Background(), pv.ApplicationID, 10)
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func TestManualBranchPreviewWhoseFirstDeployCouldNotBeQueuedIsDeployedByTheRetry(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	req := PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}
	refuseDeploys(t, f, "0")
	if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("first request err = %v, want ErrPreviewDeploy", err)
	}
	if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("retry while deploys are refused err = %v, want ErrPreviewDeploy again", err)
	}
	allowDeploys(t, f)
	if _, err := f.CreatePreview(ctx, f.actor, req); err != nil {
		t.Fatalf("retry err = %v", err)
	}
	pv := f.previews(t)[0]
	if got := f.deploymentsOf(t, pv); got != 1 {
		t.Fatalf("%d deployments after the retry, want 1", got)
	}
	if _, err := f.CreatePreview(ctx, f.actor, req); err != nil {
		t.Fatalf("third request err = %v", err)
	}
	if got := f.deploymentsOf(t, pv); got != 1 {
		t.Errorf("%d deployments after a request for a preview already deployed, want still 1", got)
	}
}

func TestPreviewDeployConcurrentRequests(t *testing.T) {
	ctx := context.Background()
	const requests = 8
	for _, tc := range []struct {
		name string
		// owed leaves the first deploy refused before the requests, so they find it owed.
		owed bool
		req  func(f *previewFixture) PreviewRequest
	}{
		{"requests for a fresh branch preview", false, func(f *previewFixture) PreviewRequest {
			return PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}
		}},
		{"requests for a branch preview whose deploy is owed", true, func(f *previewFixture) PreviewRequest {
			return PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}
		}},
		{"requests for a pull request whose deploy is owed", true, func(f *previewFixture) PreviewRequest {
			f.gh.set(nil, map[int]string{74: pullJSON(74, "open", "t", sha("a"), "acme/shop", "main")})
			return PreviewRequest{ApplicationID: f.app.ID, PullRequest: 74}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreviewFixture(t)
			req := tc.req(f)
			if tc.owed {
				refuseDeploys(t, f, "0")
				if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
					t.Fatalf("first request err = %v, want ErrPreviewDeploy", err)
				}
				allowDeploys(t, f)
			}
			errs := make(chan error, requests)
			start := make(chan struct{})
			for range requests {
				go func() {
					<-start
					_, err := f.CreatePreview(ctx, f.actor, req)
					errs <- err
				}()
			}
			close(start)
			for range requests {
				if err := <-errs; err != nil {
					t.Errorf("request err = %v", err)
				}
			}
			rows := f.previews(t)
			if len(rows) != 1 {
				t.Fatalf("%d previews, want 1", len(rows))
			}
			if got := f.deploymentsOf(t, rows[0]); got != 1 {
				t.Errorf("%d deployments, want 1", got)
			}
			f.settledPreview(t, rows[0], 1)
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

func TestRemovedPreviewEventSurvivesACancelledRequest(t *testing.T) {
	f := newPreviewFixture(t)
	open77 := f.pullRequestEvent(77, "open", "t", sha("a"), "acme/shop", "main")
	if _, err := f.hook(t, "pull_request", open77); err != nil {
		t.Fatal(err)
	}
	pv := f.previews(t)[0]
	storetest.Exec(t, f.st, `CREATE FUNCTION hold_event() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN PERFORM pg_sleep(1); RETURN NEW; END $$;
		CREATE TRIGGER hold_event BEFORE INSERT ON events FOR EACH ROW EXECUTE FUNCTION hold_event()`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		for range 400 {
			if f.previews(t)[0].Status == model.PreviewRemoving {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	_, _ = f.RemovePreview(ctx, f.actor, pv.ID)
	<-cancelled
	if ctx.Err() == nil {
		t.Fatal("the request was never cancelled")
	}
	want := fmt.Sprintf("preview %s of storefront removal requested by %s", pv.Name, f.actor.Actor())
	for range 100 {
		for _, e := range eventsOfKind(t, f.fixture, model.EventAction) {
			if e.Message == want {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("no action event says %q: the request left after the removal was committed", want)
}

func TestCutOnRune(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		limit      int
		want       string
	}{
		{"shorter than the limit", "abc", 5, "abc"},
		{"exactly the limit", "abc", 3, "abc"},
		{"ascii cut", "abcdef", 3, "abc"},
		{"a character straddling the limit is dropped", "abécd", 3, "ab"},
		{"a character ending at the limit is kept", "abécd", 4, "abé"},
		{"a three-byte character straddling the limit", "a€b", 3, "a"},
		{"a limit inside the first character", "€", 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := cutOnRune(tc.text, tc.limit)
			if got != tc.want || !utf8.ValidString(got) {
				t.Errorf("cutOnRune(%q, %d) = %q, want %q", tc.text, tc.limit, got, tc.want)
			}
		})
	}
}
