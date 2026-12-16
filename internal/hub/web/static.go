package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
)

// staticHashLen is how many hex characters of a file's SHA-256 name its version in a URL.
const staticHashLen = 12

// hashStatic returns the version of every file under root, keyed by its slash-separated path: the first
// staticHashLen hex characters of its SHA-256. It reads each file once, at start.
func hashStatic(root fs.FS) (map[string]string, error) {
	hashes := map[string]string{}
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		hashes[name] = hex.EncodeToString(sum[:])[:staticHashLen]
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("web: hash static assets: %w", err)
	}
	return hashes, nil
}

// staticURL is the template function "static": the URL of an embedded file with its version, so a changed file
// is a new URL. A name the binary does not embed is an error, which fails the template's execution.
func staticURL(hashes map[string]string) func(name string) (string, error) {
	return func(name string) (string, error) {
		hash, ok := hashes[name]
		if !ok {
			return "", fmt.Errorf("web: static file %q is not embedded", name)
		}
		segments := strings.Split(name, "/")
		for i, seg := range segments {
			segments[i] = url.PathEscape(seg)
		}
		return "/static/" + strings.Join(segments, "/") + "?v=" + hash, nil
	}
}

// staticHandler serves the files of root under /static/. A request carrying the file's current version in "v"
// can never see different bytes at that URL, so it is cached for a year; any other request revalidates.
func staticHandler(root fs.FS, hashes map[string]string) http.Handler {
	files := http.StripPrefix("/static/", http.FileServer(http.FS(root)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path[len("/static/"):]
		if v := r.URL.Query().Get("v"); v != "" && v == hashes[name] {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}
