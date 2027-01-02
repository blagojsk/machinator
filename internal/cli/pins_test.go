package cli

import (
	_ "embed"
	"slices"
	"strings"
	"testing"
)

// Every command: the ones that stay when the features that act are gone, and the ones that go with them. A command of
// stays.txt is never dropped.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func TestEveryCommandThatStaysIsKnown(t *testing.T) {
	stays, goes := strings.Split(strings.TrimSpace(staysFile), "\n"), strings.Split(strings.TrimSpace(goesFile), "\n")
	for _, command := range stays {
		t.Run(command, func(t *testing.T) {
			if slices.Contains(goes, command) {
				t.Errorf("%s is in both lists", command)
			}
			args, want := append(strings.Fields(command), "-h"), "Usage: "+Program+" "+command
			switch command {
			case "help":
				args, want = args[:1], Program+":"
			case "version":
				args, want = args[:1], Program
			}
			// The line has to name the command itself: an unknown word after hub is the flags of hub, which exits 0 too.
			code, stdout, stderr := runCLI(t, args...)
			if code != exitOK || !slices.ContainsFunc(strings.Split(stdout+stderr, "\n"), func(line string) bool {
				return line == want || strings.HasPrefix(line, want+" ")
			}) {
				first, _, _ := strings.Cut(stdout+stderr, "\n")
				t.Errorf("exit %d, %q; want exit 0 and a line of %q", code, first, want)
			}
		})
	}
}
