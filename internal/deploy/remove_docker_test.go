package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

func dockerOut(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func newDatabaseID(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(raw)
}

func redisStack(id string) string {
	return "services:\n  db:\n    image: \"redis:7-alpine\"\n    container_name: \"" + model.DatabaseContainer(id) +
		"\"\n    volumes:\n      - \"data:/data\"\nvolumes:\n  data:\n    name: \"" + model.DatabaseVolume(id) + "\"\n"
}

// TestRemoveDatabaseAgainstRealContainers brings three Redis database stacks up as the hub's compose file does and
// removes one of them: its container, volume, network and directory go, a neighbour's stay, and a repeat is ok.
func TestRemoveDatabaseAgainstRealContainers(t *testing.T) {
	root := t.TempDir()
	d := New(collect.ExecRunner{}, root)
	ctx := context.Background()

	type stack struct{ id, project string }
	var stacks []stack
	for range 3 {
		id := newDatabaseID(t)
		stacks = append(stacks, stack{id: id, project: "rmtest-e-db-" + id})
	}
	t.Cleanup(func() {
		for _, s := range stacks {
			_ = exec.Command("docker", "rm", "-fv", model.DatabaseContainer(s.id)).Run()
			_ = exec.Command("docker", "volume", "rm", "--force", model.DatabaseVolume(s.id)).Run()
			_ = exec.Command("docker", "network", "rm", s.project+"_default").Run()
		}
	})
	for _, s := range stacks {
		spec := model.DeploySpec{
			ApplicationID: s.id, ApplicationName: "db", Project: "rmtest", Environment: "e",
			Variables: map[string]string{}, Compose: redisStack(s.id),
		}
		if res, err := d.Deploy(ctx, spec, nil); err != nil {
			t.Fatalf("Deploy %s: %v\n%s", s.id, err, res.Log)
		}
	}
	has := func(kind, name string) bool {
		var out string
		switch kind {
		case "container":
			out = dockerOut(t, "ps", "--all", "--filter", "name=^"+name+"$", "--format", "{{.Names}}")
		case "volume":
			out = dockerOut(t, "volume", "ls", "--filter", "name=^"+name+"$", "--format", "{{.Name}}")
		case "network":
			out = dockerOut(t, "network", "ls", "--filter", "name=^"+name+"$", "--format", "{{.Name}}")
		}
		return out == name
	}
	first, neighbour, third := stacks[0], stacks[1], stacks[2]

	if res, err := d.RemoveDatabase(ctx, first.id); err != nil {
		t.Fatalf("RemoveDatabase: %v\n%s", err, res.Log)
	}
	if has("container", model.DatabaseContainer(first.id)) || has("volume", model.DatabaseVolume(first.id)) ||
		has("network", first.project+"_default") {
		t.Error("the first stack's container, volume or network is still there")
	}
	if _, err := os.Stat(filepath.Join(root, first.project)); !os.IsNotExist(err) {
		t.Errorf("the first stack's directory is still there: %v", err)
	}
	if !has("container", model.DatabaseContainer(neighbour.id)) || !has("volume", model.DatabaseVolume(neighbour.id)) {
		t.Error("the neighbour's container or volume was touched")
	}
	if _, err := os.Stat(filepath.Join(root, neighbour.project, model.DefaultComposePath)); err != nil {
		t.Errorf("the neighbour's directory was touched: %v", err)
	}

	if res, err := d.RemoveDatabase(ctx, first.id); err != nil {
		t.Fatalf("a second RemoveDatabase: %v\n%s", err, res.Log)
	}

	if err := os.RemoveAll(filepath.Join(root, third.project)); err != nil {
		t.Fatal(err)
	}
	if res, err := d.RemoveDatabase(ctx, third.id); err != nil {
		t.Fatalf("RemoveDatabase after the directory was deleted: %v\n%s", err, res.Log)
	}
	if has("container", model.DatabaseContainer(third.id)) || has("volume", model.DatabaseVolume(third.id)) {
		t.Error("the third stack's container or volume is still there")
	}
}
