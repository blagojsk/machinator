package web

import "net/http"

// routeMux is a ServeMux that remembers the patterns registered on it, so a
// test can walk every route the dashboard has instead of a list that goes
// stale.
type routeMux struct {
	*http.ServeMux
	patterns *[]string
}

// newRouteMux returns an empty routeMux that records into patterns.
func newRouteMux(patterns *[]string) routeMux {
	return routeMux{ServeMux: http.NewServeMux(), patterns: patterns}
}

// Handle registers a handler and records its pattern.
func (m routeMux) Handle(pattern string, h http.Handler) {
	*m.patterns = append(*m.patterns, pattern)
	m.ServeMux.Handle(pattern, h)
}

// HandleFunc registers a handler function and records its pattern.
func (m routeMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	*m.patterns = append(*m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, h)
}
