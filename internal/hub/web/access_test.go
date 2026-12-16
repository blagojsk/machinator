package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestNarrowedViewer drives the dashboard as an operator holding an operator grant on shop and a viewer grant on
// blog: the second project is drawn without a button, and a posted deploy to it is refused.
func TestNarrowedViewer(t *testing.T) {
	f := newFixture(t)
	_, _, shopApp := f.seededProject(t)
	ctx := context.Background()
	blog, err := f.org.AddProject(ctx, "blog", "")
	if err != nil {
		t.Fatal(err)
	}
	envs, _ := f.org.ListEnvironments(ctx, blog.ID)
	host, _ := f.org.HostByName(ctx, f.hostName)
	blogApp, err := f.org.AddApplication(ctx, model.Application{ProjectID: blog.ID, EnvironmentID: envs[0].ID, Name: "journal",
		Kind: model.KindCompose, Source: model.SourceOf(model.KindCompose, "github.com/x/z"), Hosts: []string{host.ID}})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := f.org.AddProject(ctx, "hidden", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.org.SetGrant(ctx, blog.ID, f.operator.user.ID, model.RoleViewer); err != nil {
		t.Fatal(err)
	}
	task, err := f.org.AddApplicationTask(ctx, model.ApplicationTask{ApplicationID: shopApp.ID, Name: "nightly",
		Argv: []string{"true"}, Schedule: "every 1h", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.org.FinishApplicationTask(ctx, task.ID, model.TaskSucceeded, "printed-by-the-task"); err != nil {
		t.Fatal(err)
	}
	op := f.signIn(t, f.operator)
	t.Run("the projects page draws the reached projects, a button only where the role allows", func(t *testing.T) {
		body := f.get(t, "/projects", op).Body.String()
		if !strings.Contains(body, "journal") || strings.Contains(body, ">hidden<") {
			t.Errorf("projects drawn wrongly:\n%s", body)
		}
		if !strings.Contains(body, "/applications/"+shopApp.ID+"/deploy") {
			t.Error("no deploy button on the project with an operator grant")
		}
		if strings.Contains(body, "/applications/"+blogApp.ID+"/deploy") {
			t.Error("a deploy button on the project with a viewer grant")
		}
		if !strings.Contains(body, "printed-by-the-task") {
			t.Error("the task list does not show last_output")
		}
	})
	t.Run("a posted deploy is 403 on the viewer grant, 404 on a project not reached", func(t *testing.T) {
		if rec := f.post(t, "/applications/"+blogApp.ID+"/deploy", url.Values{}, op); rec.Code != http.StatusForbidden {
			t.Errorf("deploy to blog = %d, want 403", rec.Code)
		}
		other, _ := f.org.AddApplication(ctx, model.Application{ProjectID: hidden.ID, EnvironmentID: mustEnv(t, f, hidden.ID),
			Name: "secret", Kind: model.KindCompose, Source: model.SourceOf(model.KindCompose, "github.com/x/h"), Hosts: []string{host.ID}})
		if rec := f.post(t, "/applications/"+other.ID+"/deploy", url.Values{}, op); rec.Code != http.StatusNotFound {
			t.Errorf("deploy to hidden = %d, want 404", rec.Code)
		}
	})
	t.Run("the host page draws no host terminal for an operator and every link for the owner", func(t *testing.T) {
		body := f.get(t, "/hosts/"+f.hostName, op).Body.String()
		if strings.Contains(body, `class="host-terminal"`) {
			t.Error("the host terminal button is drawn for an operator")
		}
		if strings.Contains(body, "/containers/web/tail") || strings.Contains(body, "/containers/web/terminal") {
			t.Error("links to a container machinator did not deploy are drawn for an operator")
		}
		owner := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner)).Body.String()
		if !strings.Contains(owner, `class="host-terminal"`) || !strings.Contains(owner, "/containers/web/tail") {
			t.Error("the owner does not see them")
		}
		if rec := f.get(t, "/hosts/"+f.hostName+"/containers/web/tail", op); rec.Code != http.StatusForbidden {
			t.Errorf("tail typed into the address bar = %d, want 403", rec.Code)
		}
	})
}

func mustEnv(t *testing.T, f *fixture, projectID string) string {
	t.Helper()
	envs, err := f.org.ListEnvironments(context.Background(), projectID)
	if err != nil || len(envs) == 0 {
		t.Fatalf("environments: %v", err)
	}
	return envs[0].ID
}
