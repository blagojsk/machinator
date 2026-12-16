package hub

import (
	"context"
	"fmt"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestPreviewReadsDoNotGrowWithPreviews is the projects page's promise for previews: the reads it makes to draw
// every application's previews cost the same number of statements for six previews as for twelve.
func TestPreviewReadsDoNotGrowWithPreviews(t *testing.T) {
	ctx := context.Background()
	f, counter := newCountedFixture(t)
	host := f.addHost(t, "web-1")
	project, err := f.org.AddProject(ctx, "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	envs, err := f.org.ListEnvironments(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	previewEnv, err := f.org.AddEnvironment(ctx, project.ID, model.PreviewEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	owner := model.Principal{OrgID: f.orgID, Reach: model.ReachAll(), Token: &model.Token{
		Name: "t", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}}}

	var bases []model.Application
	for i := 0; i < 3; i++ {
		app, err := f.org.AddApplication(ctx, model.Application{ProjectID: project.ID, EnvironmentID: envs[0].ID,
			Name: fmt.Sprintf("app%d", i), Kind: model.KindCompose,
			Source: model.SourceOf(model.KindCompose, "github.com/x/y"), Hosts: []string{host.ID}})
		if err != nil {
			t.Fatal(err)
		}
		s := model.DefaultPreviewSettings()
		s.ApplicationID, s.Enabled, s.HostID, s.MaxCount = app.ID, true, host.ID, 10
		if _, err := f.org.SetPreviewSettings(ctx, s); err != nil {
			t.Fatal(err)
		}
		bases = append(bases, app)
	}
	addPreviews := func(from, to int) {
		for _, base := range bases {
			for i := from; i < to; i++ {
				label := fmt.Sprintf("b%d", i)
				if _, _, err := f.org.CreatePreview(ctx, store.NewPreview{
					Application: model.Application{ProjectID: project.ID, EnvironmentID: previewEnv.ID,
						Name: base.Name + "-" + label, Kind: model.KindCompose, Source: base.Source, Hosts: base.Hosts},
					BaseApplicationID: base.ID, Kind: model.PreviewBranch, Label: label, Ref: label, MaxCount: 10,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	read := func() int {
		before := counter.total()
		rows, err := f.Previews(ctx, owner, PreviewFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.AllPreviewSettings(ctx, owner); err != nil {
			t.Fatal(err)
		}
		_ = rows
		return counter.total() - before
	}
	addPreviews(0, 2)
	two := read()
	addPreviews(2, 4)
	four := read()
	if rows, _ := f.Previews(ctx, owner, PreviewFilter{}); len(rows) != 12 {
		t.Fatalf("%d previews, want 12", len(rows))
	}
	if two != four || two == 0 {
		t.Errorf("the reads cost %d statements with 6 previews and %d with 12; want the same, and not none", two, four)
	}
}
