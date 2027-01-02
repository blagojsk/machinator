package storetest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Targets is one row of everything an act can name, all of it in the project shop.
type Targets struct {
	Host     model.Host
	Relay    model.Host
	Project  model.Project
	Env      model.Environment
	App      model.Application
	Task     model.ApplicationTask
	Domain   model.Domain
	Database model.Database
	Storage  model.StorageTarget
	Backup   model.Backup
	Tunnel   model.TunnelCredential
	Cloud    model.CloudCredential
	Server   model.CloudServer
	Runbook  model.Runbook
	Run      model.RunbookRun
	Preview  model.Preview
	Deployed model.Deployment
}

// ActTargets gives st a secrets key and stores a [Targets] on host and relay.
func ActTargets(t *testing.T, st *store.Store, org *store.OrgStore, host, relay model.Host) Targets {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	key := make([]byte, 32)
	_, err := rand.Read(key)
	must(err)
	must(st.UseSecretsKey(base64.StdEncoding.EncodeToString(key)))

	var a Targets
	a.Project, err = org.AddProject(ctx, "shop", "")
	must(err)
	a.Env, err = org.EnvironmentByName(ctx, a.Project.ID, "production")
	must(err)
	a.App, err = org.AddApplication(ctx, model.Application{
		ProjectID: a.Project.ID, EnvironmentID: a.Env.ID, Name: "storefront", Kind: model.KindCompose,
		Source: model.SourceOf(model.KindCompose, "https://example.test/acme/shop.git"), Hosts: []string{host.ID},
	})
	must(err)
	a.Task, err = org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: a.App.ID, Name: "nightly", Argv: []string{"true"}, Schedule: "every 1h", Enabled: true,
	})
	must(err)
	a.Domain, err = org.SetDomain(ctx, model.Domain{
		ApplicationID: a.App.ID, HostID: host.ID, Domain: "shop.example.test", Port: 8080,
	})
	must(err)
	a.Database, err = org.AddDatabase(ctx, model.Database{
		ProjectID: a.Project.ID, EnvironmentID: a.Env.ID, HostID: host.ID, Name: "shop",
		Engine: model.EngineRedis, Version: "7",
	}, "pw")
	must(err)
	a.Storage, err = org.AddStorageTarget(ctx, model.StorageTarget{
		Name: "offsite", Endpoint: "https://s3.example.test", Region: "eu", Bucket: "b", AccessKeyID: "AKIAEXAMPLE",
	}, "secret")
	must(err)
	a.Backup, err = org.AddBackup(ctx, model.Backup{
		DatabaseID: a.Database.ID, TargetID: a.Storage.ID, Key: "k", Actor: "operator",
	})
	must(err)
	a.Backup.Status = model.BackupSucceeded
	a.Tunnel, err = org.AddTunnelCredential(ctx, model.CloudflareTunnel, "edge", model.TunnelCredentialConfig{}, "", "")
	must(err)
	must(org.SetHostTunnel(ctx, host.ID, a.Tunnel.ID, "web-1.example.test", "cf-1"))
	must(org.SetHostProxy(ctx, relay.ID, true, "ops@example.test"))
	a.Host, err = org.HostByID(ctx, host.ID)
	must(err)
	a.Relay, err = org.HostByID(ctx, relay.ID)
	must(err)
	a.Cloud, err = org.AddCloudCredential(ctx, model.Hetzner, "prod", "token")
	must(err)
	a.Server, err = org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: a.Cloud.ID, Provider: model.Hetzner, ProviderID: "srv-1", Name: "web-9", Region: "r", Size: "s",
		Image: "i", Status: model.CloudServerRunning, HostID: relay.ID,
	})
	must(err)
	a.Runbook, err = org.AddRunbook(ctx, model.Runbook{
		Name: "deploy", Steps: []model.RunbookStep{{Kind: model.StepDeployApplication, Application: a.App.ID}},
	})
	must(err)
	a.Run, err = org.AddRunbookRun(ctx, a.Runbook.ID, "operator", "")
	must(err)
	a.Preview, _, err = org.CreatePreview(ctx, store.NewPreview{
		Application: model.Application{
			ProjectID: a.Project.ID, EnvironmentID: a.Env.ID, Name: "storefront-x", Kind: model.KindCompose,
			Source: a.App.Source, Hosts: []string{host.ID},
		},
		BaseApplicationID: a.App.ID, Kind: model.PreviewBranch, Label: "x", Ref: "x", MaxCount: 5,
	})
	must(err)
	rows, err := org.AddDeployments(ctx, model.Deployment{
		ApplicationID: a.App.ID, Kind: model.DeployKind, Actor: "operator",
	}, []string{host.ID})
	must(err)
	a.Deployed = rows[0]
	return a
}
