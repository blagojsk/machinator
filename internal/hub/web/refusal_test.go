package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func TestAFormShowsARefusalAndNeverACause(t *testing.T) {
	ctx := context.Background()
	f := newPlacedCloud(t)
	logged := &bytes.Buffer{}
	handler, err := New(f.svc, "v-test", slog.New(slog.NewTextHandler(logged, nil)), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f.handler = handler
	page, err := f.org.AddStatusPage(ctx, model.StatusPage{Slug: "one", Title: "One"})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	server := func(name string) url.Values {
		return url.Values{"credential": {f.cred.ID}, "name": {name}, "region": {"fsn1"}, "size": {"cx22"},
			"image": {"ubuntu-24.04"}}
	}
	status := func(slug, title string) url.Values { return url.Values{"slug": {slug}, "title": {title}} }
	editor := "/status-pages/" + strconv.FormatInt(page.ID, 10)
	check := func(name, path string, form url.Values, want int, says string) {
		t.Helper()
		logged.Reset()
		resp := f.post(t, path, form, f.owner0)
		body := resp.Body.String()
		if resp.Code != want || !strings.Contains(body, says) {
			t.Errorf("%s: %d, want %d saying %q; body: %.300s", name, resp.Code, want, says, body)
		}
		if strings.Contains(body, "disk on fire") || strings.Contains(body, "dial tcp") {
			t.Errorf("%s: the page shows a cause", name)
		}
		if want == http.StatusInternalServerError && logged.Len() == 0 {
			t.Errorf("%s: nothing was logged", name)
		}
	}

	unplaced := server("z")
	unplaced.Set("placement", "/prod")
	check("environment without its project", "/cloud", unplaced, http.StatusBadRequest,
		"an environment needs its project")
	check("server name taken", "/cloud", server("web-shop"), http.StatusBadRequest, "already exists")
	f.provider.createErr = &cloud.Error{Provider: "fake", Status: http.StatusUnprocessableEntity, Message: "no size"}
	check("provider refuses", "/cloud", server("a"), http.StatusBadRequest, "no size")
	f.provider.createErr = &cloud.Error{Provider: "fake", Status: http.StatusServiceUnavailable, Message: "busy"}
	check("provider outage", "/cloud", server("b"), http.StatusBadGateway, "busy")
	f.provider.createErr = errors.New("cloud: request: dial tcp 10.0.0.1: refused")
	check("provider unreachable", "/cloud", server("c"), http.StatusInternalServerError, "internal error")
	f.provider.createErr = nil
	check("page title", "/status-pages", status("two", ""), http.StatusBadRequest, "status page title is required")
	check("page renamed to nothing", editor, status("one", ""), http.StatusBadRequest,
		"status page title is required")

	storetest.Exec(t, f.st, `CREATE FUNCTION fail_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'disk on fire'; END $$`)
	for _, table := range []string{"hosts", "status_pages"} {
		storetest.Exec(t, f.st, `CREATE TRIGGER fail_write BEFORE INSERT OR UPDATE ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION fail_write()`)
	}
	check("server with a failing store", "/cloud", server("d"), http.StatusInternalServerError, "internal error")
	check("page with a failing store", "/status-pages", status("two", "Two"), http.StatusInternalServerError,
		"internal error")
	check("page save with a failing store", editor, status("one", "Again"), http.StatusInternalServerError,
		"internal error")
}
