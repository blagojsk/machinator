package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// previewFixture is an organization with one project, a base application in production, and a preview environment.
type previewFixture struct {
	st      *store.Store
	orgID   string
	org     *store.OrgStore
	project model.Project
	prodEnv model.Environment
	prevEnv model.Environment
	base    model.Application
}

func newPreviewFixture(t *testing.T) *previewFixture {
	t.Helper()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)
	st.Clock = func() time.Time { return base }
	project, env := projectWithProduction(t, org, "shop")
	prev, err := org.AddEnvironment(ctx, project.ID, model.PreviewEnvironment)
	if err != nil {
		t.Fatalf("AddEnvironment: %v", err)
	}
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "web", Kind: model.KindDockerfile,
		Hosts: []string{"host0001"},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return &previewFixture{st: st, orgID: orgID, org: org, project: project, prodEnv: env, prevEnv: prev, base: app}
}

// newPreview is the input for the pull request preview of a number, named like the plan names it.
func (f *previewFixture) newPreview(number int, max int) store.NewPreview {
	return store.NewPreview{
		Application: model.Application{
			ProjectID: f.project.ID, EnvironmentID: f.prevEnv.ID, Name: "web-pr-" + itoa(number),
			Kind: model.KindDockerfile, Hosts: []string{"host0001"},
		},
		BaseApplicationID: f.base.ID, Kind: model.PreviewPullRequest, Repository: "acme/shop", Number: number,
		Ref: "feature", Commit: "aaaaaaa", MaxCount: max,
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var out []byte
	for ; n > 0; n /= 10 {
		out = append([]byte{byte('0' + n%10)}, out...)
	}
	return string(out)
}

func (f *previewFixture) create(t *testing.T, number int) model.Preview {
	t.Helper()
	p, created, err := f.org.CreatePreview(context.Background(), f.newPreview(number, 20))
	if err != nil || !created {
		t.Fatalf("CreatePreview(%d) = %+v, %v, %v", number, p, created, err)
	}
	return p
}

func TestPreviewChecksRefuseWhatTheModelRefuses(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	const setting = `INSERT INTO preview_settings (org_id, application_id, %s, created_at, updated_at)
		VALUES ($1, $2, %s, now(), now())`
	const row = `INSERT INTO previews (org_id, id, base_application_id, kind, status, %s, created_at, updated_at)
		VALUES ($1, $3, $2, %s, now(), now())`
	tests := []struct {
		name  string
		query string
	}{
		{"max_count 0", fmt.Sprintf(setting, "max_count", "0")},
		{"max_count 21", fmt.Sprintf(setting, "max_count", "21")},
		{"max_age_days 0", fmt.Sprintf(setting, "max_age_days", "0")},
		{"max_age_days 91", fmt.Sprintf(setting, "max_age_days", "91")},
		{"cpus 0", fmt.Sprintf(setting, "cpus", "0")},
		{"memory 16777215", fmt.Sprintf(setting, "memory", "16777215")},
		{"kind", fmt.Sprintf(row, "removal_reason", "'tag', 'active', ''")},
		{"status", fmt.Sprintf(row, "removal_reason", "'branch', 'gone', ''")},
		{"removal_reason", fmt.Sprintf(row, "removal_reason", "'branch', 'active', 'because'")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := []any{f.orgID, f.base.ID}
			if strings.Contains(tt.query, "$3") {
				args = append(args, "aaaaaaaa")
			}
			err := f.st.Exec(ctx, tt.query, args...)
			if err == nil || !strings.Contains(err.Error(), "check constraint") {
				t.Errorf("err = %v, want a check constraint violation", err)
			}
		})
	}
	t.Run("the edges are accepted", func(t *testing.T) {
		const q = `INSERT INTO preview_settings (org_id, application_id, max_count, max_age_days, cpus, memory,
			created_at, updated_at) VALUES ($1, $2, 20, 90, 64, 16777216, now(), now())`
		if err := f.st.Exec(ctx, q, f.orgID, f.base.ID); err != nil {
			t.Errorf("edges refused: %v", err)
		}
	})
}

func TestPreviewForeignKeysRefuseAndCascade(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	p := f.create(t, 12)

	t.Run("a base application with a preview is not deleted", func(t *testing.T) {
		if err := f.st.Exec(ctx, `DELETE FROM applications WHERE id = $1`, f.base.ID); err == nil {
			t.Error("the base was deleted")
		}
	})
	t.Run("a preview's own application is not deleted", func(t *testing.T) {
		if err := f.st.Exec(ctx, `DELETE FROM applications WHERE id = $1`, p.ApplicationID); err == nil {
			t.Error("the preview's application was deleted")
		}
	})
	t.Run("the keys are NO ACTION and not RESTRICT", func(t *testing.T) {
		n := count(t, f.st, `SELECT COUNT(*) FROM pg_constraint WHERE conrelid = 'previews'::regclass
			AND contype = 'f' AND confdeltype = 'a' AND confrelid = 'applications'::regclass`)
		if n != 2 {
			t.Errorf("%d foreign keys on applications are NO ACTION, want 2", n)
		}
	})
	t.Run("deleting an application deletes its settings", func(t *testing.T) {
		other, err := f.org.AddApplication(ctx, model.Application{
			ProjectID: f.project.ID, EnvironmentID: f.prodEnv.ID, Name: "api", Kind: model.KindCompose})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.org.SetPreviewSettings(ctx, settingsFor(other.ID)); err != nil {
			t.Fatal(err)
		}
		if err := f.org.DeleteApplication(ctx, other.ID); err != nil {
			t.Fatal(err)
		}
		if n := count(t, f.st, `SELECT COUNT(*) FROM preview_settings WHERE application_id = $1`, other.ID); n != 0 {
			t.Errorf("%d settings rows are left", n)
		}
	})
	t.Run("deleting the organization removes every row of both tables in one statement", func(t *testing.T) {
		if _, err := f.org.SetPreviewSettings(ctx, settingsFor(f.base.ID)); err != nil {
			t.Fatal(err)
		}
		if err := f.st.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, f.orgID); err != nil {
			t.Fatalf("the organization was refused: %v", err)
		}
		for _, table := range []string{"previews", "preview_settings", "applications"} {
			if n := count(t, f.st, `SELECT COUNT(*) FROM `+table+` WHERE org_id = $1`, f.orgID); n != 0 {
				t.Errorf("%d rows of %s are left", n, table)
			}
		}
	})
}

func settingsFor(applicationID string) model.PreviewSettings {
	s := model.DefaultPreviewSettings()
	s.ApplicationID, s.Enabled, s.HostID = applicationID, true, "host0001"
	return s
}

func TestPreviewMigrationRunsTwice(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	f.create(t, 1)
	body, err := store.MigrationBody("038_previews.sql")
	if err != nil {
		t.Fatal(err)
	}
	policies := func() int {
		return count(t, f.st, `SELECT COUNT(*) FROM pg_policies WHERE tablename IN ('previews', 'preview_settings')`)
	}
	before := policies()
	if before != 2 {
		t.Fatalf("the migration wrote %d policies, want 2", before)
	}
	if err := f.st.Exec(ctx, body); err != nil {
		t.Fatalf("the file run a second time: %v", err)
	}
	if after := policies(); after != before {
		t.Errorf("a second run changed the policies from %d to %d", before, after)
	}
	if n := count(t, f.st, `SELECT COUNT(*) FROM previews`); n != 1 {
		t.Errorf("a second run changed the rows: %d previews", n)
	}
}

func TestPreviewSettings(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	t.Run("an application with no row reads as the defaults", func(t *testing.T) {
		got, err := f.org.PreviewSettings(ctx, f.base.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := model.DefaultPreviewSettings()
		want.ApplicationID = f.base.ID
		if got != want {
			t.Errorf("settings = %+v, want %+v", got, want)
		}
	})
	t.Run("a write is stored and the poll columns survive the next write", func(t *testing.T) {
		if _, err := f.org.SetPreviewSettings(ctx, settingsFor(f.base.ID)); err != nil {
			t.Fatal(err)
		}
		if err := f.org.SetPreviewPoll(ctx, f.base.ID, base, "github answered 500"); err != nil {
			t.Fatal(err)
		}
		again := settingsFor(f.base.ID)
		again.MaxCount = 5
		got, err := f.org.SetPreviewSettings(ctx, again)
		if err != nil {
			t.Fatal(err)
		}
		if got.MaxCount != 5 || got.PollError != "github answered 500" || !got.PolledAt.Equal(base) {
			t.Errorf("settings = %+v, want max_count 5 with the poll kept", got)
		}
	})
	t.Run("an invalid write is refused", func(t *testing.T) {
		bad := settingsFor(f.base.ID)
		bad.MaxCount = 0
		if _, err := f.org.SetPreviewSettings(ctx, bad); !errors.Is(err, model.ErrInvalidPreview) {
			t.Errorf("err = %v, want ErrInvalidPreview", err)
		}
	})
	t.Run("the sweep reads enabled settings of every organization", func(t *testing.T) {
		got, err := f.st.Across().PolledPreviewSettingsAcrossOrganizations(ctx)
		if err != nil || len(got) != 1 || got[0].OrgID != f.orgID {
			t.Errorf("polled = %+v, %v", got, err)
		}
	})
}

func TestCreatePreview(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()

	t.Run("two goroutines creating one pull request leave one row and one application", func(t *testing.T) {
		var wg sync.WaitGroup
		results := make([]bool, 6)
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, created, err := f.org.CreatePreview(ctx, f.newPreview(7, 20))
				if err != nil {
					t.Errorf("CreatePreview: %v", err)
				}
				results[i] = created
			}()
		}
		wg.Wait()
		made := 0
		for _, c := range results {
			if c {
				made++
			}
		}
		if made != 1 {
			t.Errorf("%d callers created it, want 1", made)
		}
		if n := count(t, f.st, `SELECT COUNT(*) FROM previews WHERE number = 7`); n != 1 {
			t.Errorf("%d rows, want 1", n)
		}
		if n := count(t, f.st, `SELECT COUNT(*) FROM applications WHERE name = 'web-pr-7'`); n != 1 {
			t.Errorf("%d applications, want 1", n)
		}
	})

	t.Run("the preview names its base and carries the name", func(t *testing.T) {
		p, err := f.org.PreviewForPullRequest(ctx, f.base.ID, "acme/shop", 7)
		if err != nil {
			t.Fatal(err)
		}
		if p.Name != "web-pr-7" || p.ProjectID != f.project.ID || p.Status != model.PreviewActive || p.Commit != "aaaaaaa" {
			t.Errorf("preview = %+v", p)
		}
		if got, err := f.org.PreviewByApplication(ctx, p.ApplicationID); err != nil || got.ID != p.ID {
			t.Errorf("PreviewByApplication = %+v, %v", got, err)
		}
		if got, err := f.org.ListApplications(ctx, store.ApplicationFilter{EnvironmentID: f.prevEnv.ID}); err != nil ||
			len(got) != 1 || got[0].PreviewOf != f.base.ID {
			t.Errorf("the preview application = %+v, %v; want preview_of %s", got, err, f.base.ID)
		}
	})

	t.Run("a name the environment holds is refused", func(t *testing.T) {
		if _, err := f.org.AddApplication(ctx, model.Application{
			ProjectID: f.project.ID, EnvironmentID: f.prevEnv.ID, Name: "web-pr-99", Kind: model.KindCompose}); err != nil {
			t.Fatal(err)
		}
		_, _, err := f.org.CreatePreview(ctx, f.newPreview(99, 20))
		if !errors.Is(err, store.ErrNameTaken) {
			t.Errorf("err = %v, want ErrNameTaken", err)
		}
		if n := count(t, f.st, `SELECT COUNT(*) FROM previews WHERE number = 99`); n != 0 {
			t.Errorf("a row was written: %d", n)
		}
	})

	t.Run("the limit counts active and removing", func(t *testing.T) {
		live, err := f.org.CountLivePreviews(ctx, f.base.ID)
		if err != nil || live != 1 {
			t.Fatalf("live = %d, %v", live, err)
		}
		if _, _, err := f.org.CreatePreview(ctx, f.newPreview(8, 1)); !errors.Is(err, store.ErrPreviewLimit) {
			t.Errorf("err = %v, want ErrPreviewLimit", err)
		}
		if _, _, err := f.org.CreatePreview(ctx, f.newPreview(8, 2)); err != nil {
			t.Errorf("one below the limit: %v", err)
		}
	})

	t.Run("a branch preview is its own key", func(t *testing.T) {
		in := f.newPreview(0, 20)
		in.Application.Name, in.Kind, in.Repository, in.Label = "web-login", model.PreviewBranch, "", "login"
		p, created, err := f.org.CreatePreview(ctx, in)
		if err != nil || !created || p.Kind != model.PreviewBranch || p.Name != "web-login" {
			t.Errorf("branch preview = %+v, %v, %v", p, created, err)
		}
	})

	t.Run("another organization's handle reads nothing", func(t *testing.T) {
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		o := f.st.Org(other.ID)
		list, err := o.Previews(ctx, store.PreviewFilter{})
		if err != nil || list == nil || len(list) != 0 {
			t.Errorf("list = %v, %v; want an empty non-nil list", list, err)
		}
		if _, err := o.PreviewForPullRequest(ctx, f.base.ID, "acme/shop", 7); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if _, _, err := o.CreatePreview(ctx, f.newPreview(70, 20)); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("creating under another organization's base = %v, want ErrNotFound", err)
		}
	})

	t.Run("every list is non-nil when empty", func(t *testing.T) {
		list, err := f.org.Previews(ctx, store.PreviewFilter{ProjectID: "nobody"})
		if err != nil || list == nil {
			t.Errorf("Previews = %v, %v", list, err)
		}
		list, err = f.org.PullRequestPreviews(ctx, "acme/none", 1)
		if err != nil || list == nil {
			t.Errorf("PullRequestPreviews = %v, %v", list, err)
		}
		list, err = f.org.PreviewsOnHost(ctx, "nowhere")
		if err != nil || list == nil {
			t.Errorf("PreviewsOnHost = %v, %v", list, err)
		}
		list, err = f.st.Across().RemovingPreviewsAcrossOrganizations(ctx)
		if err != nil || list == nil {
			t.Errorf("RemovingPreviewsAcrossOrganizations = %v, %v", list, err)
		}
	})
}

func TestSetPreviewCommitIsACompareAndSet(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	p := f.create(t, 3)
	var wg sync.WaitGroup
	moved := make([]bool, 8)
	for i := range moved {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := f.org.SetPreviewCommit(ctx, p.ID, "aaaaaaa", "bbbbbbb")
			if err != nil {
				t.Errorf("SetPreviewCommit: %v", err)
			}
			moved[i] = ok
		}()
	}
	wg.Wait()
	n := 0
	for _, m := range moved {
		if m {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d callers moved the commit, want exactly 1", n)
	}
	if got, _ := f.org.PreviewByID(ctx, p.ID); got.Commit != "bbbbbbb" {
		t.Errorf("commit = %q", got.Commit)
	}
}

func TestPreviewRemovalLifecycle(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	a := f.st.Across()

	t.Run("a claim younger than its age is refused, an older one taken, a cleared one taken at once", func(t *testing.T) {
		p := f.create(t, 21)
		if moved, err := f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed); err != nil || !moved {
			t.Fatalf("MarkPreviewRemoving = %v, %v", moved, err)
		}
		if moved, _ := f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed); moved {
			t.Error("a removing preview was marked again")
		}
		age := 25 * time.Minute
		if ok, err := a.ClaimPreviewRemoval(ctx, p.ID, base, base.Add(-age)); err != nil || !ok {
			t.Fatalf("first claim = %v, %v", ok, err)
		}
		if ok, _ := a.ClaimPreviewRemoval(ctx, p.ID, base.Add(time.Minute), base.Add(time.Minute-age)); ok {
			t.Error("a claim younger than its age was taken")
		}
		if ok, _ := a.ClaimPreviewRemoval(ctx, p.ID, base.Add(age+time.Minute), base.Add(time.Minute)); !ok {
			t.Error("an older claim was not taken")
		}
		if err := f.org.ReleasePreviewClaim(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if ok, _ := a.ClaimPreviewRemoval(ctx, p.ID, base, base.Add(-age)); !ok {
			t.Error("a cleared claim was not taken at once")
		}
	})

	t.Run("a failure counts, keeps its error and clears the answer", func(t *testing.T) {
		p := f.create(t, 22)
		if _, err := f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed); err != nil {
			t.Fatal(err)
		}
		if err := f.org.SetPreviewDowned(ctx, p.ID, base); err != nil {
			t.Fatal(err)
		}
		attempts, err := f.org.FailPreviewRemoval(ctx, p.ID, "the host is offline")
		if err != nil || attempts != 1 {
			t.Fatalf("FailPreviewRemoval = %d, %v", attempts, err)
		}
		got, _ := f.org.PreviewByID(ctx, p.ID)
		if got.DownedAt != nil || got.LastError != "the host is offline" || got.Attempts != 1 {
			t.Errorf("preview = %+v", got)
		}
		if _, err := f.org.FailPreviewRemoval(ctx, "nothing", "x"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("finishing a dismissed pull request preview keeps the row with no application", func(t *testing.T) {
		p := f.create(t, 23)
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalDismissed)
		was, err := f.org.FinishPreviewRemoval(ctx, p.ID)
		if err != nil || was.ApplicationID != p.ApplicationID {
			t.Fatalf("FinishPreviewRemoval = %+v, %v", was, err)
		}
		got, err := f.org.PreviewByID(ctx, p.ID)
		if err != nil || got.Status != model.PreviewDismissed || got.ApplicationID != "" || got.Name != "web-pr-23" {
			t.Errorf("kept row = %+v, %v", got, err)
		}
		if n := count(t, f.st, `SELECT COUNT(*) FROM applications WHERE id = $1`, p.ApplicationID); n != 0 {
			t.Error("the application is still there")
		}
	})

	t.Run("finishing an expired pull request preview keeps it expired", func(t *testing.T) {
		p := f.create(t, 24)
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalExpired)
		if _, err := f.org.FinishPreviewRemoval(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.PreviewByID(ctx, p.ID); got.Status != model.PreviewExpired {
			t.Errorf("status = %s", got.Status)
		}
	})

	t.Run("finishing a closed pull request preview deletes the row", func(t *testing.T) {
		p := f.create(t, 25)
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed)
		if _, err := f.org.FinishPreviewRemoval(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.org.PreviewByID(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("finishing a dismissed branch preview deletes the row", func(t *testing.T) {
		in := f.newPreview(0, 20)
		in.Application.Name, in.Kind, in.Repository, in.Label = "web-x", model.PreviewBranch, "", "x"
		p, _, err := f.org.CreatePreview(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalDismissed)
		if _, err := f.org.FinishPreviewRemoval(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.org.PreviewByID(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("a preview that is not removing is not finished", func(t *testing.T) {
		p := f.create(t, 26)
		if _, err := f.org.FinishPreviewRemoval(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("an expired row is revived by the same key, with a new application", func(t *testing.T) {
		p := f.create(t, 27)
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalExpired)
		f.org.FinishPreviewRemoval(ctx, p.ID)
		same, created, err := f.org.CreatePreview(ctx, f.newPreview(27, 20))
		if err != nil || created || same.Status != model.PreviewExpired {
			t.Fatalf("without Revive = %+v, %v, %v; want the expired row untouched", same, created, err)
		}
		in := f.newPreview(27, 20)
		in.Revive, in.Commit = true, "ccccccc"
		got, created, err := f.org.CreatePreview(ctx, in)
		if err != nil || !created || got.ID != p.ID || got.Status != model.PreviewActive || got.Commit != "ccccccc" ||
			got.ApplicationID == "" || got.RemovalReason != model.RemovalNone {
			t.Errorf("revived = %+v, %v, %v", got, created, err)
		}
	})

	t.Run("expiry reads the injected instant", func(t *testing.T) {
		p := f.create(t, 28)
		f.org.TouchPreviewDeployed(ctx, p.ApplicationID, base)
		got, err := a.ExpiredPreviewsAcrossOrganizations(ctx, base.AddDate(0, 0, 13))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range got {
			if e.ID == p.ID {
				t.Error("a preview deployed 13 days ago is expired at 14")
			}
		}
		got, _ = a.ExpiredPreviewsAcrossOrganizations(ctx, base.AddDate(0, 0, 15))
		found := false
		for _, e := range got {
			found = found || e.ID == p.ID
		}
		if !found {
			t.Error("a preview deployed 15 days ago is not expired at 14")
		}
	})

	t.Run("an idle row is deleted by the delete of its kind", func(t *testing.T) {
		p := f.create(t, 29)
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalDismissed)
		f.org.FinishPreviewRemoval(ctx, p.ID)
		if ok, err := f.org.DeleteIdlePreview(ctx, p.ID); err != nil || !ok {
			t.Errorf("DeleteIdlePreview = %v, %v", ok, err)
		}
		live := f.create(t, 30)
		if ok, _ := f.org.DeleteIdlePreview(ctx, live.ID); ok {
			t.Error("a live preview was deleted as idle")
		}
	})
}

func TestPreviewsOnHostAndMarkAll(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := context.Background()
	f.create(t, 1)
	f.create(t, 2)
	got, err := f.org.PreviewsOnHost(ctx, "host0001")
	if err != nil || len(got) != 2 {
		t.Fatalf("PreviewsOnHost = %v, %v", got, err)
	}
	n, err := f.org.MarkPreviewsRemoving(ctx, f.base.ID, model.RemovalDisabled)
	if err != nil || n != 2 {
		t.Fatalf("MarkPreviewsRemoving = %d, %v", n, err)
	}
	removing, _ := f.st.Across().RemovingPreviewsAcrossOrganizations(ctx)
	if len(removing) != 2 || removing[0].RemovalReason != model.RemovalDisabled {
		t.Errorf("removing = %+v", removing)
	}
}

// TestPreviewGuards is task 2.4 and 2.3 at the store: a preview's application is changed through its base, and
// nothing above a live preview is deleted or renamed.
func TestPreviewGuards(t *testing.T) {
	ctx := context.Background()
	rowOf := func(t *testing.T, f *previewFixture, id string) model.Application {
		t.Helper()
		a, err := f.org.ApplicationByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	t.Run("a preview's application is not updated, set or deleted", func(t *testing.T) {
		f := newPreviewFixture(t)
		p := f.create(t, 5)
		before := rowOf(t, f, p.ApplicationID)
		renamed := before
		renamed.Name = "other"
		if _, err := f.org.UpdateApplication(ctx, renamed); !errors.Is(err, store.ErrIsPreview) {
			t.Errorf("UpdateApplication = %v, want ErrIsPreview", err)
		}
		ports := model.ServiceSettings{Ports: []string{"8080:80"}}
		settings := model.RuntimeSettings{Services: map[string]model.ServiceSettings{"web-pr-5": ports}}
		if _, err := f.org.SetApplicationSettings(ctx, p.ApplicationID, settings); !errors.Is(err, store.ErrIsPreview) {
			t.Errorf("SetApplicationSettings = %v, want ErrIsPreview", err)
		}
		if err := f.org.DeleteApplication(ctx, p.ApplicationID); !errors.Is(err, store.ErrIsPreview) {
			t.Errorf("DeleteApplication = %v, want ErrIsPreview", err)
		}
		after := rowOf(t, f, p.ApplicationID)
		if before.Name != after.Name || before.UpdatedAt != after.UpdatedAt || len(after.Settings.Services) != 0 {
			t.Errorf("the row changed: %+v -> %+v", before, after)
		}
	})
	t.Run("an application that is no preview is changed as before", func(t *testing.T) {
		f := newPreviewFixture(t)
		changed := f.base
		changed.Name = "web2"
		if got, err := f.org.UpdateApplication(ctx, changed); err != nil || got.Name != "web2" {
			t.Errorf("UpdateApplication = %+v, %v", got, err)
		}
		if _, err := f.org.SetApplicationSettings(ctx, f.base.ID, model.RuntimeSettings{}); err != nil {
			t.Errorf("SetApplicationSettings = %v", err)
		}
	})
	for _, status := range []string{"active", "removing", "dismissed", "expired", "none"} {
		t.Run("deletes above a "+status+" preview", func(t *testing.T) {
			live := status == "active" || status == "removing"
			cases := []struct {
				name string
				del  func(f *previewFixture) error
			}{
				{"application", func(f *previewFixture) error { return f.org.DeleteApplication(ctx, f.base.ID) }},
				{"environment", func(f *previewFixture) error { return f.org.DeleteEnvironment(ctx, f.prodEnv.ID) }},
				{"project", func(f *previewFixture) error { return f.org.DeleteProject(ctx, f.project.ID) }},
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					f := newPreviewFixture(t)
					var p model.Preview
					if status != "none" {
						p = f.create(t, 6)
						switch status {
						case "removing":
							f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed)
						case "dismissed":
							f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalDismissed)
							f.org.FinishPreviewRemoval(ctx, p.ID)
						case "expired":
							f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalExpired)
							f.org.FinishPreviewRemoval(ctx, p.ID)
						}
					}
					err := c.del(f)
					if live {
						if !errors.Is(err, store.ErrHasPreviews) {
							t.Fatalf("delete = %v, want ErrHasPreviews", err)
						}
						if _, err := f.org.PreviewByID(ctx, p.ID); err != nil {
							t.Errorf("the preview is gone: %v", err)
						}
						if _, err := f.org.ApplicationByID(ctx, f.base.ID); err != nil {
							t.Errorf("the base is gone: %v", err)
						}
						return
					}
					if err != nil {
						t.Fatalf("delete = %v, want nil", err)
					}
					if n := count(t, f.st, `SELECT COUNT(*) FROM previews`); n != 0 {
						t.Errorf("%d previews rows are left", n)
					}
				})
			}
		})
	}
	t.Run("a rename above a live preview is refused and a description alone is not", func(t *testing.T) {
		f := newPreviewFixture(t)
		f.create(t, 9)
		if _, err := f.org.UpdateProject(ctx, f.project.ID, "shop2", ""); !errors.Is(err, store.ErrHasPreviews) {
			t.Errorf("UpdateProject rename = %v, want ErrHasPreviews", err)
		}
		if _, err := f.org.UpdateProject(ctx, f.project.ID, "shop", "a new description"); err != nil {
			t.Errorf("UpdateProject description = %v", err)
		}
		if _, err := f.org.UpdateEnvironment(ctx, f.prevEnv.ID, "previews"); !errors.Is(err, store.ErrHasPreviews) {
			t.Errorf("UpdateEnvironment rename = %v, want ErrHasPreviews", err)
		}
		if _, err := f.org.UpdateEnvironment(ctx, f.prodEnv.ID, "live"); err != nil {
			t.Errorf("UpdateEnvironment of production = %v", err)
		}
		if got, _ := f.org.ProjectByID(ctx, f.project.ID); got.Name != "shop" {
			t.Errorf("project = %q", got.Name)
		}
	})
	t.Run("a rename with no live preview goes through", func(t *testing.T) {
		f := newPreviewFixture(t)
		p := f.create(t, 9)
		f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed)
		f.org.FinishPreviewRemoval(ctx, p.ID)
		if _, err := f.org.UpdateProject(ctx, f.project.ID, "shop2", ""); err != nil {
			t.Errorf("UpdateProject = %v", err)
		}
		if _, err := f.org.UpdateEnvironment(ctx, f.prevEnv.ID, "previews"); err != nil {
			t.Errorf("UpdateEnvironment = %v", err)
		}
	})
}

func TestPreviewOwedDeployIsRecordedWhereTheFactIsStated(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	owed := func(t *testing.T, id string) bool {
		t.Helper()
		p, err := f.org.PreviewByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return p.ClaimedAt != nil
	}
	t.Run("a created preview", func(t *testing.T) {
		if p := f.create(t, 40); !owed(t, p.ID) {
			t.Error("a created preview owes no deploy")
		}
	})
	t.Run("a revived preview", func(t *testing.T) {
		p := f.create(t, 41)
		if _, err := f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalDismissed); err != nil {
			t.Fatal(err)
		}
		if _, err := f.org.FinishPreviewRemoval(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		n := f.newPreview(41, 20)
		n.Revive = true
		got, created, err := f.org.CreatePreview(ctx, n)
		if err != nil || !created || !owed(t, got.ID) {
			t.Errorf("revive = %+v, %v, %v; want a revived preview that owes a deploy", got, created, err)
		}
	})
	t.Run("a moved commit", func(t *testing.T) {
		p := f.create(t, 42)
		if _, _, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview"); err != nil || owed(t, p.ID) {
			t.Fatalf("queue = %v; owed = %v, want it cleared", err, owed(t, p.ID))
		}
		if moved, err := f.org.SetPreviewCommit(ctx, p.ID, "aaaaaaa", "bbbbbbb"); err != nil || !moved || !owed(t, p.ID) {
			t.Errorf("SetPreviewCommit = %v, %v; owed = %v, want a deploy owed", moved, err, owed(t, p.ID))
		}
	})
}

func TestQueueOwedPreviewDeploy(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	t.Run("queues once, from the row's commit, and clears the record", func(t *testing.T) {
		p := f.create(t, 50)
		rows, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview")
		if err != nil || !queued || len(rows) != 1 || rows[0].Ref != "aaaaaaa" || rows[0].Actor != "preview" ||
			rows[0].Kind != model.DeployKind {
			t.Fatalf("QueueOwedPreviewDeploy = %+v, %v, %v", rows, queued, err)
		}
		if rows, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview"); err != nil || queued || rows != nil {
			t.Errorf("second QueueOwedPreviewDeploy = %+v, %v, %v, want nothing queued", rows, queued, err)
		}
		if got, _ := f.org.ListDeployments(ctx, p.ApplicationID, 10); len(got) != 1 {
			t.Errorf("%d deployments, want 1", len(got))
		}
	})
	for _, tc := range []struct {
		name, before, want string
		number             int
	}{
		{"the sweep's not-queued error is cleared", store.PreviewNotQueued, "", 70},
		{"the not-queued error with its reason is cleared", store.PreviewNotQueued + ": the application has no host",
			"", 71},
		{"another error is kept", "the address is already used on the preview host",
			"the address is already used on the preview host", 72},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := f.create(t, tc.number)
			if err := f.org.SetPreviewError(ctx, p.ApplicationID, tc.before); err != nil {
				t.Fatal(err)
			}
			if _, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview"); err != nil || !queued {
				t.Fatalf("QueueOwedPreviewDeploy = %v, %v", queued, err)
			}
			got, err := f.org.PreviewByID(ctx, p.ID)
			if err != nil || got.LastError != tc.want {
				t.Errorf("last_error = %q, %v; want %q", got.LastError, err, tc.want)
			}
		})
	}
	t.Run("the sweep's error is not written once a queue has cleared the owed record", func(t *testing.T) {
		p := f.create(t, 73)
		if err := f.org.SetPreviewNotQueued(ctx, p.ApplicationID, store.PreviewNotQueued); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.PreviewByID(ctx, p.ID); got.LastError != store.PreviewNotQueued {
			t.Fatalf("last_error = %q while the deploy is owed, want the sweep's error", got.LastError)
		}
		if _, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview"); err != nil || !queued {
			t.Fatalf("QueueOwedPreviewDeploy = %v, %v", queued, err)
		}
		if err := f.org.SetPreviewNotQueued(ctx, p.ApplicationID, store.PreviewNotQueued); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.PreviewByID(ctx, p.ID); got.LastError != "" {
			t.Errorf("last_error = %q after the queue cleared the record, want it empty", got.LastError)
		}
	})
	t.Run("the sweep's error is not written on a preview whose removal is claimed", func(t *testing.T) {
		p := f.create(t, 74)
		if moved, err := f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed); err != nil || !moved {
			t.Fatalf("MarkPreviewRemoving = %v, %v", moved, err)
		}
		if ok, err := f.st.Across().ClaimPreviewRemoval(ctx, p.ID, base, base); err != nil || !ok {
			t.Fatalf("ClaimPreviewRemoval = %v, %v", ok, err)
		}
		if err := f.org.SetPreviewNotQueued(ctx, p.ApplicationID, store.PreviewNotQueued); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.PreviewByID(ctx, p.ID); got.LastError != "" {
			t.Errorf("last_error = %q on a removing preview, want it empty", got.LastError)
		}
	})
	t.Run("a branch preview deploys its branch", func(t *testing.T) {
		n := f.newPreview(51, 20)
		n.Kind, n.Number, n.Label, n.Commit = model.PreviewBranch, 0, "x", ""
		n.Application.Name = "web-x"
		p, _, err := f.org.CreatePreview(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		rows, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "alice")
		if err != nil || !queued || len(rows) != 1 || rows[0].Ref != "feature" {
			t.Errorf("QueueOwedPreviewDeploy = %+v, %v, %v, want the branch", rows, queued, err)
		}
	})
	t.Run("a removing preview drops the record and queues nothing", func(t *testing.T) {
		p := f.create(t, 52)
		if _, err := f.org.MarkPreviewRemoving(ctx, p.ID, model.RemovalClosed); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.PreviewByID(ctx, p.ID); got.ClaimedAt != nil {
			t.Errorf("claimed_at = %v on a removing preview, want none", got.ClaimedAt)
		}
		if _, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview"); err != nil || queued {
			t.Errorf("QueueOwedPreviewDeploy = %v, %v, want nothing queued", queued, err)
		}
		if got, _ := f.org.ListDeployments(ctx, p.ApplicationID, 10); len(got) != 0 {
			t.Errorf("%d deployments of a removing preview, want none", len(got))
		}
	})
	t.Run("a failure rolls back and leaves the deploy owed", func(t *testing.T) {
		p := f.create(t, 53)
		storetest.Exec(t, f.st, `UPDATE applications SET hosts = '{}' WHERE id = $1`, p.ApplicationID)
		if _, queued, err := f.org.QueueOwedPreviewDeploy(ctx, p.ID, "preview"); !errors.Is(err, store.ErrNoHosts) || queued {
			t.Fatalf("QueueOwedPreviewDeploy = %v, %v, want ErrNoHosts", queued, err)
		}
		if got, _ := f.org.PreviewByID(ctx, p.ID); got.ClaimedAt == nil {
			t.Error("the record was cleared by a failed attempt")
		}
	})
	t.Run("the sweep lists only what has been owed long enough", func(t *testing.T) {
		p := f.create(t, 54)
		across := f.st.Across()
		if got, err := across.OwedPreviewDeploysAcrossOrganizations(ctx, base); err != nil || containsPreview(got, p.ID) {
			t.Errorf("owed since base = %v, %v, want %s left out", got, err, p.ID)
		}
		if got, err := across.OwedPreviewDeploysAcrossOrganizations(ctx, base.Add(time.Minute)); err != nil ||
			!containsPreview(got, p.ID) {
			t.Errorf("owed before base+1m = %v, %v, want %s", got, err, p.ID)
		}
	})
}

func containsPreview(rows []model.Preview, id string) bool {
	for _, r := range rows {
		if r.ID == id {
			return true
		}
	}
	return false
}
