package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func TestCreateDeployKeySource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	actor := f.principal("operator")

	src, err := f.CreateDeployKeySource(ctx, actor, "ci")
	if err != nil {
		t.Fatalf("CreateDeployKeySource: %v", err)
	}
	if src.Kind != model.DeployKeySource {
		t.Errorf("kind = %q, want deploy_key", src.Kind)
	}
	if !strings.HasPrefix(src.PublicKey, "ssh-ed25519 ") {
		t.Errorf("public key = %q, want an ssh-ed25519 line", src.PublicKey)
	}

	t.Run("the private half is sealed and readable only by the store", func(t *testing.T) {
		config, err := f.org.GitSourceConfig(ctx, src.ID)
		if err != nil {
			t.Fatalf("GitSourceConfig: %v", err)
		}
		if !strings.Contains(config.PrivateKey, "OPENSSH PRIVATE KEY") {
			t.Errorf("private key = %q, want an OpenSSH container", config.PrivateKey)
		}
		encoded, err := json.Marshal(src)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(encoded), "PRIVATE KEY") {
			t.Errorf("the encoded record carries the private key: %s", encoded)
		}
	})

	t.Run("it records an action event", func(t *testing.T) {
		var found bool
		for _, e := range f.events.take() {
			if e.Kind == model.EventAction && strings.Contains(e.Message, "deploy key source ci added by operator") {
				found = true
			}
		}
		if !found {
			t.Error("no action event naming the actor")
		}
	})

	t.Run("a second source of the same name is refused", func(t *testing.T) {
		if _, err := f.CreateDeployKeySource(ctx, actor, "ci"); err == nil {
			t.Error("a duplicate name was accepted")
		}
	})
}

func TestCreateGitHubAppSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	actor := f.principal("operator")
	key := appKeyPEM(t)

	for _, tc := range []struct {
		name           string
		appID          string
		installationID string
		key            string
		secret         string
		wantErr        bool
	}{
		{name: "complete", appID: "123456", installationID: "789", key: key, secret: "s3cret"},
		{name: "app id is not a number", appID: "abc", installationID: "789", key: key, secret: "s3cret", wantErr: true},
		{name: "installation id is not a number", appID: "1", installationID: "x", key: key, secret: "s3cret", wantErr: true},
		{name: "the key does not parse", appID: "1", installationID: "2", key: "nonsense", secret: "s3cret", wantErr: true},
		{name: "no webhook secret", appID: "1", installationID: "2", key: key, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := f.CreateGitHubAppSource(ctx, actor, "app-"+tc.name,
				tc.appID, tc.installationID, tc.key, tc.secret)
			if tc.wantErr {
				if err == nil {
					t.Fatal("it was accepted")
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateGitHubAppSource: %v", err)
			}
			if src.PublicKey != "" {
				t.Errorf("public key = %q, want empty for a github app", src.PublicKey)
			}
			config, err := f.org.GitSourceConfig(ctx, src.ID)
			if err != nil {
				t.Fatalf("GitSourceConfig: %v", err)
			}
			if config.WebhookSecret != tc.secret || config.AppPrivateKey != tc.key {
				t.Error("the sealed configuration does not hold what was given")
			}
		})
	}
}

func TestDeleteGitSourceRefusedWhileInUse(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)

	src, err := f.CreateDeployKeySource(ctx, f.actor, "ci")
	if err != nil {
		t.Fatalf("CreateDeployKeySource: %v", err)
	}
	app := f.app
	app.SourceID = src.ID
	if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}

	if err := f.DeleteGitSource(ctx, f.actor, src.ID); !errors.Is(err, ErrGitSourceInUse) {
		t.Fatalf("err = %v, want ErrGitSourceInUse", err)
	}

	app.SourceID = ""
	if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if err := f.DeleteGitSource(ctx, f.actor, src.ID); err != nil {
		t.Fatalf("DeleteGitSource: %v", err)
	}
	if _, err := f.ResolveGitSource(ctx, f.actor, "ci"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

// TestDeployCarriesTheDeployKey is the payload assertion: an application on a
// deploy-key source is sent the private key, in clear, over the agent's own
// channel and nowhere else.
func TestDeployCarriesTheDeployKey(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	src, err := f.CreateDeployKeySource(ctx, f.actor, "ci")
	if err != nil {
		t.Fatalf("CreateDeployKeySource: %v", err)
	}
	app := f.app
	app.SourceID = src.ID
	app.BaseDir = "services/api"
	app.WatchPaths = []string{"services/api", "shared"}
	if app, err = f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}

	agent := &deployAgent{commit: strings.Repeat("a", 40)}
	startDeployAgent(t, f, agent, f.host.ID)
	if _, err := f.Deploy(ctx, f.actor, app, "v1.2.3", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	f.settled(t, 1)
	sent := agent.commands()
	if len(sent) != 1 {
		t.Fatalf("the host received %d commands, want 1", len(sent))
	}
	cmd := sent[0]
	if cmd.Deploy == nil {
		t.Fatal("the command carries no deploy spec")
	}

	if cmd.Deploy.DeployKey == "" || !strings.Contains(cmd.Deploy.DeployKey, "OPENSSH PRIVATE KEY") {
		t.Error("the spec carries no deploy key")
	}
	if cmd.Deploy.CloneURL != "" {
		t.Errorf("clone url = %q, want empty for a deploy key", cmd.Deploy.CloneURL)
	}
	if cmd.Deploy.BaseDir != "services/api" {
		t.Errorf("base dir = %q, want services/api", cmd.Deploy.BaseDir)
	}
	if cmd.Deploy.Ref != "v1.2.3" {
		t.Errorf("ref = %q, want v1.2.3", cmd.Deploy.Ref)
	}
}

// TestDeployCarriesAMintedCloneURL is the other half: a GitHub App's
// installation token reaches the host inside a url and nothing else.
func TestDeployCarriesAMintedCloneURL(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_minted"}`))
	}))
	t.Cleanup(server.Close)
	f.githubAPIBase, f.github = server.URL, server.Client()

	src, err := f.CreateGitHubAppSource(ctx, f.actor, "forge", "123456", "789", appKeyPEM(t), "s3cret")
	if err != nil {
		t.Fatalf("CreateGitHubAppSource: %v", err)
	}
	app := f.app
	app.SourceID = src.ID
	app.Source = model.Source{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"}
	if app, err = f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}

	agent := &deployAgent{commit: strings.Repeat("b", 40)}
	startDeployAgent(t, f, agent, f.host.ID)
	if _, err := f.Deploy(ctx, f.actor, app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	f.settled(t, 1)
	sent := agent.commands()
	if len(sent) != 1 {
		t.Fatalf("the host received %d commands, want 1", len(sent))
	}
	cmd := sent[0]
	if cmd.Deploy == nil {
		t.Fatal("the command carries no deploy spec")
	}

	want := "https://x-access-token:ghs_minted@github.com/acme/shop.git"
	if cmd.Deploy.CloneURL != want {
		t.Errorf("clone url = %q, want %q", cmd.Deploy.CloneURL, want)
	}
	if cmd.Deploy.Source.URL != "https://github.com/acme/shop.git" {
		t.Errorf("source url = %q, want the bare one", cmd.Deploy.Source.URL)
	}
	if cmd.Deploy.DeployKey != "" {
		t.Errorf("deploy key = %q, want empty for a github app", cmd.Deploy.DeployKey)
	}
}

func TestGitHubHookDeploy(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	const secret = "s3cret"
	src, err := f.CreateGitHubAppSource(ctx, f.actor, "forge", "123456", "789", appKeyPEM(t), secret)
	if err != nil {
		t.Fatalf("CreateGitHubAppSource: %v", err)
	}
	app := f.app
	app.SourceID = src.ID
	app.Source = model.Source{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"}
	app.BaseDir = "services/api"
	app.WatchPaths = []string{"services/api", "shared"}
	if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	head := strings.Repeat("c", 40)

	for _, tc := range []struct {
		name      string
		body      string
		signature func(body []byte) string
		wantRows  int
		wantErr   error
	}{
		{
			name:     "a push under a watched path deploys",
			body:     pushBody("refs/heads/main", head, `[{"modified":["services/api/main.go"]}]`),
			wantRows: 1,
		},
		{
			name:     "a push under another watched path deploys",
			body:     pushBody("refs/heads/main", head, `[{"added":["shared/util.go"]}]`),
			wantRows: 1,
		},
		{
			name:     "a push that touched nothing watched is skipped",
			body:     pushBody("refs/heads/main", head, `[{"modified":["services/web/index.html"]}]`),
			wantRows: 0,
		},
		{
			name:     "a push with no file list at all deploys",
			body:     pushBody("refs/heads/main", head, `[]`),
			wantRows: 1,
		},
		{
			name:     "a truncated commit list deploys",
			body:     pushBody("refs/heads/main", head, truncatedCommits()),
			wantRows: 1,
		},
		{
			name:     "a push to another branch is skipped",
			body:     pushBody("refs/heads/wip", head, `[{"modified":["services/api/main.go"]}]`),
			wantRows: 0,
		},
		{
			name:     "a push to another repository is skipped",
			body:     `{"ref":"refs/heads/main","after":"` + head + `","repository":{"full_name":"acme/other"},"commits":[]}`,
			wantRows: 0,
		},
		{
			name:      "a wrong signature is not found",
			body:      pushBody("refs/heads/main", head, `[]`),
			signature: func([]byte) string { return "sha256=" + strings.Repeat("0", 64) },
			wantErr:   store.ErrNotFound,
		},
		{
			name:      "a missing signature is not found",
			body:      pushBody("refs/heads/main", head, `[]`),
			signature: func([]byte) string { return "" },
			wantErr:   store.ErrNotFound,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			signature := signBody(secret, body)
			if tc.signature != nil {
				signature = tc.signature(body)
			}
			rows, err := f.GitHubHookDeploy(ctx, src.ID, "", signature, body)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("GitHubHookDeploy: %v", err)
			}
			if len(rows) != tc.wantRows {
				t.Fatalf("queued %d deployments, want %d", len(rows), tc.wantRows)
			}
			for _, row := range rows {
				if row.Actor != HookActor {
					t.Errorf("actor = %q, want %q", row.Actor, HookActor)
				}
				if row.Ref != head {
					t.Errorf("ref = %q, want the pushed commit %q", row.Ref, head)
				}
			}
		})
	}

	t.Run("an unknown source is not found", func(t *testing.T) {
		body := []byte(pushBody("refs/heads/main", head, `[]`))
		_, err := f.GitHubHookDeploy(ctx, "deadbeef", "", signBody(secret, body), body)
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

// TestGitHubHookDeployRespectsALapsedOrganization is the lapse gate's other
// door for a git source: AuthenticateHost and AuthenticateToken both check
// requireOpenOrganization once their credential has checked out, but a
// signed push, like a signed deploy hook, authenticates by its own HMAC and
// reaches neither, so it has to ask on its own -- otherwise a disabled
// organization's existing GitHub App would go on deploying pushes after
// every other door in the hub had closed.
func TestGitHubHookDeployRespectsALapsedOrganization(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	const secret = "s3cret"
	src, err := f.CreateGitHubAppSource(ctx, f.actor, "forge", "123456", "789", appKeyPEM(t), secret)
	if err != nil {
		t.Fatalf("CreateGitHubAppSource: %v", err)
	}
	app := f.app
	app.SourceID = src.ID
	app.Source = model.Source{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"}
	if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}

	svc := New(f.st, Config{
		CommandTimeout: 2 * time.Second, DeployTimeout: 2 * time.Second, Hosted: true,
	}, f.events)

	head := strings.Repeat("e", 40)
	body := []byte(pushBody("refs/heads/main", head, `[]`))

	if err := f.st.SetOrganizationDisabled(ctx, f.orgID, f.clock.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}
	if _, err := svc.GitHubHookDeploy(ctx, src.ID, "", signBody(secret, body), body); !errors.Is(err, ErrOrganizationDisabled) {
		t.Errorf("GitHubHookDeploy on a disabled organization = %v, want ErrOrganizationDisabled", err)
	}

	if err := svc.EnableOrganization(ctx, f.orgID, "test"); err != nil {
		t.Fatalf("EnableOrganization: %v", err)
	}
	// Not polling, so the queued deployment settles as failed rather than
	// waiting out CommandTimeout -- irrelevant here, since what this asserts
	// is only that reopening the organization lifts the gate itself.
	if err := f.org.SetHostOnline(ctx, f.host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	if _, err := svc.GitHubHookDeploy(ctx, src.ID, "", signBody(secret, body), body); errors.Is(err, ErrOrganizationDisabled) {
		t.Error("GitHubHookDeploy on a reopened organization still refused as disabled")
	}
}

// TestGitHubHookDeployQueuesNothingWhenOneMatchIsUndeployable is the
// preflight: a push naming two applications on the same source, one with no
// hosts, must queue neither rather than deploy the first and then fail on
// the second -- a manual redelivery after fixing the second would otherwise
// queue the first all over again.
func TestGitHubHookDeployQueuesNothingWhenOneMatchIsUndeployable(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	src, err := f.CreateGitHubAppSource(ctx, f.actor, "forge", "123456", "789", appKeyPEM(t), "s3cret")
	if err != nil {
		t.Fatalf("CreateGitHubAppSource: %v", err)
	}

	deployable := f.app
	deployable.SourceID = src.ID
	deployable.Source = model.Source{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"}
	if _, err := f.UpdateApplication(ctx, f.actor, deployable); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}

	homeless, err := f.AddApplication(ctx, f.actor, model.Application{
		ProjectID:     deployable.ProjectID,
		EnvironmentID: deployable.EnvironmentID,
		Name:          "homeless",
		Kind:          model.KindCompose,
		SourceID:      src.ID,
		Source:        model.Source{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"},
		// No hosts: this is the application the preflight must catch.
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	head := strings.Repeat("d", 40)
	body := []byte(pushBody("refs/heads/main", head, `[]`))
	rows, err := f.GitHubHookDeploy(ctx, src.ID, "", signBody("s3cret", body), body)
	if !errors.Is(err, ErrNoHosts) {
		t.Fatalf("err = %v, want ErrNoHosts", err)
	}
	if len(rows) != 0 {
		t.Errorf("queued %d deployments on a refused push, want 0", len(rows))
	}

	deployments, err := f.Deployments(ctx, f.actor, deployable.ID, 0)
	if err != nil {
		t.Fatalf("Deployments: %v", err)
	}
	if len(deployments) != 0 {
		t.Errorf("the deployable application still got %d deployments queued", len(deployments))
	}
	if _, err := f.Deployments(ctx, f.actor, homeless.ID, 0); err != nil {
		t.Fatalf("Deployments(homeless): %v", err)
	}
}

// pushBody is GitHub's push payload with only the keys this hub reads.
func pushBody(ref, after, commits string) string {
	return fmt.Sprintf(`{"ref":%q,"after":%q,"repository":{"full_name":"acme/shop"},"commits":%s}`,
		ref, after, commits)
}

// truncatedCommits is as many commits as GitHub will ever send, none of which
// touches a watched path: the point is that the hub deploys anyway, because a
// list that long is not the whole push.
func truncatedCommits() string {
	commits := make([]string, pushCommitLimit)
	for i := range commits {
		commits[i] = fmt.Sprintf(`{"modified":["docs/%d.md"]}`, i)
	}
	return "[" + strings.Join(commits, ",") + "]"
}

// signBody is what a forge puts in X-Hub-Signature-256.
func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
