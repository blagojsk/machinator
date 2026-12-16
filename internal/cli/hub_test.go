package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestFailedStartupDoesNotRecordHostedMode is the guard for recording
// hub_settings.hosted only once startup has actually succeeded: a startup
// that fails before its listener is up must leave the row exactly as it was,
// so a failed self-hosted attempt against a database a hosted hub is already
// using can never flip it to false and let a management command bypass that
// hub's host limit.
func TestFailedStartupDoesNotRecordHostedMode(t *testing.T) {
	dsn := storetest.DSN(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0", "--hosted")

	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if hosted, err := st.HubHosted(context.Background()); err != nil || !hosted {
		t.Fatalf("HubHosted = %v, %v; want true once the hosted hub has started", hosted, err)
	}

	// A second, self-hosted startup on the address the first hub is already
	// bound to fails at net.Listen -- before, with the mode written up
	// front, this would have recorded false over a database a hosted hub is
	// still using.
	code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", addr)
	if code == exitOK {
		t.Fatalf("a second hub bound to %s did not fail to start; stderr:\n%s", addr, stderr)
	}

	if hosted, err := st.HubHosted(context.Background()); err != nil || !hosted {
		t.Errorf("HubHosted = %v, %v; want it still true after a startup that failed before listening",
			hosted, err)
	}

	cancel()
	waitExit(t, done)
}

// TestHubSMTPURL covers the --smtp-url flag as the operator meets it: its help names invitation email and what
// its absence costs, and a URL the mailer cannot use stops the hub before it serves anything.
func TestHubSMTPURL(t *testing.T) {
	t.Setenv("MACHINATOR_SMTP_URL", "")
	t.Setenv("MACHINATOR_DATABASE_URL", "")

	t.Run("help names invitation email", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "hub", "--help")
		if code != exitOK {
			t.Fatalf("exit %d, want %d", code, exitOK)
		}
		for _, want := range []string{"invitation email", "an invitation is created but not sent"} {
			if out := stdout + stderr; !strings.Contains(out, want) {
				t.Errorf("hub --help does not contain %q:\n%s", want, out)
			}
		}
	})

	t.Run("a bad url refuses to start with the message alert.New gives", func(t *testing.T) {
		t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
		dsn := storetest.DSN(t)
		code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0",
			"--smtp-url", "https://mail.example.com:587?from=a@example.com")
		if code != exitError {
			t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr)
		}
		want := "alert: MACHINATOR_SMTP_URL scheme must be smtp or smtps"
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q does not contain %q", stderr, want)
		}
	})

	t.Run("a good url starts", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, done, _ := startHub(t, ctx, "hub", "--database-url", storetest.DSN(t), "--listen", "127.0.0.1:0",
			"--smtp-url", "smtp://mail.example.com:587?from=a@example.com")
		cancel()
		waitExit(t, done)
	})
}

// TestHubRefusesWithoutSecretsKeyForEverySealedKind is the door check of useDirectKey for each kind of sealed
// value the rotation inventory holds: a hub with only one of them and no key refuses and names it.
func TestHubRefusesWithoutSecretsKeyForEverySealedKind(t *testing.T) {
	tests := []struct {
		name string
		kind string
		seed func(t *testing.T, org *store.OrgStore, project model.Project, env model.Environment, hostID string)
	}{
		{"a deploy hook secret", "deploy hook secrets", func(t *testing.T, org *store.OrgStore,
			project model.Project, env model.Environment, _ string) {
			app, err := org.AddApplication(context.Background(), model.Application{
				ProjectID: project.ID, EnvironmentID: env.ID, Name: "web", Kind: model.KindCompose})
			if err != nil {
				t.Fatalf("AddApplication: %v", err)
			}
			if _, err := org.SetHookSecret(context.Background(), app.ID); err != nil {
				t.Fatalf("SetHookSecret: %v", err)
			}
		}},
		{"a managed database", "managed databases", func(t *testing.T, org *store.OrgStore,
			project model.Project, env model.Environment, hostID string) {
			_, err := org.AddDatabase(context.Background(), model.Database{
				ProjectID: project.ID, EnvironmentID: env.ID, HostID: hostID,
				Name: "orders", Engine: model.EnginePostgreSQL, Version: "18-alpine"}, "password")
			if err != nil {
				t.Fatalf("AddDatabase: %v", err)
			}
		}},
		{"a storage target", "storage targets", func(t *testing.T, org *store.OrgStore, _ model.Project,
			_ model.Environment, _ string) {
			_, err := org.AddStorageTarget(context.Background(), model.StorageTarget{
				Name: "s3", Endpoint: "https://s3.example.com", Region: "r", Bucket: "b", AccessKeyID: "k"}, "secret")
			if err != nil {
				t.Fatalf("AddStorageTarget: %v", err)
			}
		}},
		{"an engine target URL", "engine target URLs", func(t *testing.T, org *store.OrgStore, _ model.Project,
			_ model.Environment, hostID string) {
			_, _, err := org.SetEngineTarget(context.Background(), store.EngineTargetInput{
				HostID: hostID, Kind: model.EngineKindPostgreSQL, Name: "ext", URL: "postgres://u:p@h/db"})
			if err != nil {
				t.Fatalf("SetEngineTarget: %v", err)
			}
		}},
		{"nothing sealed", "", func(*testing.T, *store.OrgStore, model.Project, model.Environment, string) {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			dsn := storetest.DSN(t)
			st, err := store.Open(ctx, dsn)
			if err != nil {
				t.Fatalf("store.Open: %v", err)
			}
			if err := st.UseSecretsKey(randomKey(t)); err != nil {
				t.Fatalf("UseSecretsKey: %v", err)
			}
			rec, err := st.AddOrganization(ctx, "sealed")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			org := st.Org(rec.ID)
			project, err := org.AddProject(ctx, "shop", "")
			if err != nil {
				t.Fatalf("AddProject: %v", err)
			}
			env, err := org.EnvironmentByName(ctx, project.ID, "production")
			if err != nil {
				t.Fatalf("EnvironmentByName: %v", err)
			}
			host, _, err := org.AddHost(ctx, "db-1")
			if err != nil {
				t.Fatalf("AddHost: %v", err)
			}
			tt.seed(t, org, project, env, host.ID)
			_ = st.Close()

			fresh, err := store.Open(ctx, dsn)
			if err != nil {
				t.Fatalf("store.Open: %v", err)
			}
			defer func() { _ = fresh.Close() }()
			err = useDirectKey(ctx, fresh, "")
			if tt.kind == "" {
				if err != nil {
					t.Fatalf("a hub holding nothing sealed refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "MACHINATOR_SECRETS_KEY") ||
				!strings.Contains(err.Error(), "1 "+tt.kind) {
				t.Errorf("useDirectKey = %v, want a refusal naming 1 %s", err, tt.kind)
			}
		})
	}
}
