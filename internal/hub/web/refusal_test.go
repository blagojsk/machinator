package web

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAFormShowsARefusalAndNeverACause(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	owner := f.signIn(t, f.owner)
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

	status := func(slug, title string) url.Values { return url.Values{"slug": {slug}, "title": {title}} }
	editor := "/status-pages/" + strconv.FormatInt(page.ID, 10)
	check := func(name, path string, form url.Values, want int, says string) {
		t.Helper()
		logged.Reset()
		resp := f.post(t, path, form, owner)
		body := resp.Body.String()
		if resp.Code != want || !strings.Contains(body, says) {
			t.Errorf("%s: %d, want %d saying %q; body: %.300s", name, resp.Code, want, says, body)
		}
		if strings.Contains(body, "disk on fire") {
			t.Errorf("%s: the page shows a cause", name)
		}
		if want == http.StatusInternalServerError && logged.Len() == 0 {
			t.Errorf("%s: nothing was logged", name)
		}
	}

	check("page title", "/status-pages", status("two", ""), http.StatusBadRequest, "status page title is required")
	check("page renamed to nothing", editor, status("one", ""), http.StatusBadRequest,
		"status page title is required")

	storetest.Exec(t, f.st, `CREATE FUNCTION fail_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'disk on fire'; END $$`)
	storetest.Exec(t, f.st, `CREATE TRIGGER fail_write BEFORE INSERT OR UPDATE ON status_pages
		FOR EACH ROW EXECUTE FUNCTION fail_write()`)
	check("page with a failing store", "/status-pages", status("two", "Two"), http.StatusInternalServerError,
		"internal error")
	check("page save with a failing store", editor, status("one", "Again"), http.StatusInternalServerError,
		"internal error")
}
