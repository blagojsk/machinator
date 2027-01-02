package hub

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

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
