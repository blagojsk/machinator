package web

import (
	"embed"
	"fmt"
	"html/template"
)

// templateFiles holds the page templates; the binary carries them, so a
// deployment is still one file. staticFiles holds the vendored front-end
// assets the dashboard serves at /static/.
//
//go:embed templates/*.html
var templateFiles embed.FS

//go:embed static
var staticFiles embed.FS

// pageNames are the templates New parses, each paired with layout.html. The
// hosted mode's three are parsed in both modes and reached in one: a template
// costs nothing to parse, and the routes are what the switch decides.
var pageNames = []string{
	"fleet", "projects", "host", "events", "checks", "statuspages", "statuspage-editor",
	"cloud", "deployment", "admin", "stacks", "login", "sessions", "statuspage", "runbooks", "alerts", "tail", "terminal",
	"signup", "billing", "message", "twofactor", "enrol", "security", "invite", "members", "consent", "tokens",
}

// parseTemplates builds one *template.Template per page: layout.html plus
// that page's own file. Every page file defines "content" and "title", so
// parsing all of them into one shared template set would make each page's
// "content" the last one to win; pairing each with layout.html on its own
// keeps them from ever colliding, while every page still shares layout.html's
// text and this package's FuncMap.
func parseTemplates(hosted, oauthOn, singleSignOn bool, staticHashes map[string]string) (
	map[string]*template.Template, error) {
	funcs := formatFuncs()
	// Whether this hub is the paid product is a property of the whole
	// binary's run, not of any one page's data, so it reaches the templates
	// as a function rather than as a field every page struct would have to
	// carry and every handler would have to remember to set.
	funcs["hosted"] = func() bool { return hosted }
	funcs["oauthOn"] = func() bool { return oauthOn }
	funcs["singleSignOn"] = func() bool { return singleSignOn }
	funcs["static"] = staticURL(staticHashes)
	out := make(map[string]*template.Template, len(pageNames))
	for _, name := range pageNames {
		t, err := template.New("layout.html").Funcs(funcs).
			ParseFS(templateFiles, "templates/layout.html", "templates/partials.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("web: parse %s template: %w", name, err)
		}
		out[name] = t
	}
	return out, nil
}
