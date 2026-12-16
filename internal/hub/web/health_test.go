package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// reportHealth ingests a report of the fixture's host holding the seeded application's compose project, with one
// container running well and one unhealthy.
func (f *fixture) reportHealth(t *testing.T, app model.Application) {
	t.Helper()
	ctx := context.Background()
	principal := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed"}, Reach: model.ReachAll()}
	host, err := f.svc.ResolveHost(ctx, principal, f.hostName)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	project := "shop-production-web-" + app.ID
	if _, err := f.svc.Ingest(ctx, host, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true,
		Containers: []model.Container{
			{ID: "h1", Name: "shop-web-1", State: "running", Health: model.HealthHealthy,
				Labels: map[string]string{"com.docker.compose.project": project}},
			{ID: "h2", Name: "shop-worker-1", State: "running", Health: model.HealthUnhealthy,
				Labels: map[string]string{"com.docker.compose.project": project}},
			{ID: "h3", Name: "plain-1", State: "running", Health: model.HealthNone},
			{ID: "h4", Name: "cron-1", State: "exited"},
		},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
}

func TestHealthOnPages(t *testing.T) {
	f := newFixture(t)
	_, _, app := f.seededProject(t)
	f.reportHealth(t, app)
	session := f.signIn(t, f.owner)

	t.Run("the projects page shows the degraded application", func(t *testing.T) {
		body := f.get(t, "/projects", session).Body.String()
		if !strings.Contains(body, `class="badge health-degraded">degraded</span>`) {
			t.Errorf("projects page does not show a degraded health badge: %s", body)
		}
	})
	t.Run("the host page shows it in the applications table, the container rows and the stacks", func(t *testing.T) {
		body := f.get(t, "/hosts/"+f.hostName, session).Body.String()
		apps := body[strings.Index(body, "<h2>Applications</h2>"):strings.Index(body, "<h2>Proxy</h2>")]
		if !strings.Contains(apps, `health-degraded">degraded`) {
			t.Errorf("the Applications table does not show degraded: %s", apps)
		}
		containers := body[strings.Index(body, "<h2>Containers</h2>"):]
		for _, want := range []string{`health-unhealthy">unhealthy`, `health-healthy">healthy`, `health-none">none`} {
			if !strings.Contains(containers, want) {
				t.Errorf("the Containers table does not show %q: %s", want, containers)
			}
		}
		stacks := body[strings.Index(body, "<h2>Stacks</h2>"):strings.Index(body, "<h2>Containers</h2>")]
		if !strings.Contains(stacks, `health-degraded">degraded`) {
			t.Errorf("the Stacks table does not show degraded: %s", stacks)
		}
	})
	t.Run("a container whose health is not known shows a dash", func(t *testing.T) {
		body := f.get(t, "/hosts/"+f.hostName, session).Body.String()
		containers := body[strings.Index(body, "<h2>Containers</h2>"):]
		if strings.Contains(containers, `health-">`) {
			t.Errorf("an empty health rendered an empty badge: %s", containers)
		}
	})
	t.Run("a viewer of another organization sees neither", func(t *testing.T) {
		other := preference(orgCookie, f.otherOrgID)
		member := f.signIn(t, f.member)
		if rec := f.get(t, "/hosts/"+f.hostName, member, other); rec.Code != http.StatusNotFound {
			t.Errorf("GET the host through the other organization = %d, want 404", rec.Code)
		}
		if body := f.get(t, "/projects", member, other).Body.String(); strings.Contains(body, "health-degraded") {
			t.Errorf("the other organization's projects page shows this organization's health: %s", body)
		}
	})
}

// TestDiscoveredHealthOnHostPage: a discovered application carries its health on the host page.
func TestDiscoveredHealthOnHostPage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	principal := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed"}, Reach: model.ReachAll()}
	host, err := f.svc.ResolveHost(ctx, principal, f.hostName)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if _, err := f.svc.Ingest(ctx, host, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true,
		Containers: []model.Container{
			{ID: "d1", Name: "blog-web-1", State: "running", Health: model.HealthUnhealthy,
				Labels: map[string]string{"com.docker.compose.project": "blog"}},
		},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	body := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner)).Body.String()
	discovered := body[strings.Index(body, "<h2>Discovered applications</h2>"):strings.Index(body, "<h2>Stacks</h2>")]
	if !strings.Contains(discovered, "<td>blog</td>") || !strings.Contains(discovered, `health-degraded">degraded`) {
		t.Errorf("the Discovered applications table = %s, want blog degraded", discovered)
	}
}
