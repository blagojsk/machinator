package api

import (
	_ "embed"
	"slices"
	"strings"
	"testing"
)

// Every route of a hosted hub's API: the ones that stay when the features that act are gone, and the ones that go with
// them. A route of stays.txt is never dropped.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func TestEveryRouteThatStaysIsServed(t *testing.T) {
	stays, goes := strings.Split(strings.TrimSpace(staysFile), "\n"), strings.Split(strings.TrimSpace(goesFile), "\n")
	a := &api{svc: newHostedHub(t, true).svc, version: testVersion}
	var served []string
	for _, ep := range a.table() {
		served = append(served, ep.Method+" "+ep.Pattern)
	}
	for _, route := range stays {
		if !slices.Contains(served, route) {
			t.Errorf("%s stays and is not served", route)
		}
		if slices.Contains(goes, route) {
			t.Errorf("%s is in both lists", route)
		}
	}
	for _, route := range served {
		if !slices.Contains(stays, route) && !slices.Contains(goes, route) {
			t.Errorf("%s is served and is in neither list", route)
		}
	}
}
