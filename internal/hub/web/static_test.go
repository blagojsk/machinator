package web

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

// wantHash is the version a file must carry, computed here the way the spec says: the first 12 hex characters
// of its SHA-256.
func wantHash(t *testing.T, name string) string {
	t.Helper()
	data, err := staticFiles.ReadFile("static/" + name)
	if err != nil {
		t.Fatalf("read static/%s: %v", name, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12]
}

var staticURLRe = regexp.MustCompile(`/static/[^"'\s)]*`)

func TestRenderedPagesVersionTheirStaticURLs(t *testing.T) {
	f := newFixture(t)
	owner := f.signIn(t, f.owner)
	tests := []struct {
		name string
		path string
		want []string
	}{
		{"the fleet page", "/", []string{"uPlot.min.css", "app.css", "htmx.min.js"}},
		{"the host page", "/hosts/" + f.hostName, []string{"uPlot.min.css", "app.css", "htmx.min.js", "uPlot.iife.min.js"}},
		{"a status page", "/status/" + f.statusPageSlug, []string{"uPlot.min.css", "app.css", "htmx.min.js"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.get(t, tt.path, owner)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200; body: %s", tt.path, rec.Code, rec.Body)
			}
			urls := staticURLRe.FindAllString(rec.Body.String(), -1)
			got := map[string]bool{}
			for _, u := range urls {
				name, v, ok := strings.Cut(strings.TrimPrefix(u, "/static/"), "?v=")
				if !ok {
					t.Errorf("%s has no ?v=", u)
					continue
				}
				if want := wantHash(t, name); v != want {
					t.Errorf("%s: v = %q, want %q", u, v, want)
				}
				got[name] = true
			}
			for _, name := range tt.want {
				if !got[name] {
					t.Errorf("page does not name %s; found %v", name, urls)
				}
			}
		})
	}
}

func TestTemplatesNeverWriteAStaticURLByHand(t *testing.T) {
	err := fs.WalkDir(templateFiles, "templates", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := templateFiles.ReadFile(name)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "/static/") {
			t.Errorf("%s writes a literal /static/ URL; use {{static \"name\"}}", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStaticTemplateFunc(t *testing.T) {
	root := fstest.MapFS{"a.css": {Data: []byte("body{}")}, "sub/b.js": {Data: []byte("x")}}
	hashes, err := hashStatic(root)
	if err != nil {
		t.Fatalf("hashStatic: %v", err)
	}
	tests := []struct {
		name    string
		tmpl    string
		want    string
		wantErr bool
	}{
		{"a known file", `{{static "a.css"}}`, "/static/a.css?v=" + hashes["a.css"], false},
		{"a file in a directory", `{{static "sub/b.js"}}`, "/static/sub/b.js?v=" + hashes["sub/b.js"], false},
		{"an unknown file", `{{static "nope.css"}}`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpl := template.Must(template.New("t").Funcs(template.FuncMap{"static": staticURL(hashes)}).Parse(tt.tmpl))
			var out strings.Builder
			err := tmpl.Execute(&out, nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Execute error = %v, want error %v", err, tt.wantErr)
			}
			if !tt.wantErr && out.String() != tt.want {
				t.Errorf("Execute = %q, want %q", out.String(), tt.want)
			}
		})
	}
}

func TestStaticCacheControl(t *testing.T) {
	root, err := fs.Sub(staticFiles, "static")
	if err != nil {
		t.Fatal(err)
	}
	hashes, err := hashStatic(root)
	if err != nil {
		t.Fatal(err)
	}
	h := staticHandler(root, hashes)
	current := wantHash(t, "app.css")
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"the file's own version", "/static/app.css?v=" + current, "public, max-age=31536000, immutable"},
		{"no version", "/static/app.css", "no-cache"},
		{"another build's version", "/static/app.css?v=000000000000", "no-cache"},
		{"another file's version", "/static/app.css?v=" + wantHash(t, "htmx.min.js"), "no-cache"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.url, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", tt.url, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.want {
				t.Errorf("Cache-Control = %q, want %q", got, tt.want)
			}
		})
	}
}
