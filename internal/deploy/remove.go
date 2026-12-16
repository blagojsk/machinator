package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/blagojsk/machinator/internal/model"
)

// RemoveDatabase takes one managed database's container, volume and directory off this host. Every name it acts on is
// built from databaseID, which must be eight hex characters; nothing a caller typed reaches docker.
//
// Success is judged by what is left: two listings must exit zero and not hold the exact name. A listing that fails
// says nothing about the object, and the directory, which holds the compose file for the next attempt and the
// database's password, is removed only after both have shown nothing there.
func (d *Deployer) RemoveDatabase(ctx context.Context, databaseID string) (Result, error) {
	log := newBuildLog(model.DeploySpec{}, nil)
	if !applicationIDPattern.MatchString(databaseID) {
		return Result{Log: log.String()}, fmt.Errorf("%q is not a database id", databaseID)
	}
	container := model.DatabaseContainer(databaseID)
	volume := model.DatabaseVolume(databaseID)

	dirs, err := d.databaseDirectories(databaseID)
	if err != nil {
		return Result{Log: log.String()}, err
	}
	var own string
	switch {
	case len(dirs) > 1:
		log.note("more than one directory ends -db-" + databaseID + "; none is brought down or removed")
	case len(dirs) == 1:
		composeFile := filepath.Join(dirs[0], model.DefaultComposePath)
		if declaresContainer(composeFile, container) {
			own = dirs[0]
			if _, err := d.down(ctx, log, filepath.Base(own), composeFile); err != nil {
				log.note("the stack could not be brought down: " + err.Error())
			}
		} else {
			log.note(dirs[0] + " does not declare " + container + "; it is left as it is")
		}
	}

	if _, err := d.exec(ctx, log, nil, "docker", "rm", "--force", "--volumes", container); err != nil {
		log.note("the container could not be removed by name: " + err.Error())
	}
	if _, err := d.exec(ctx, log, nil, "docker", "volume", "rm", "--force", volume); err != nil {
		log.note("the volume could not be removed by name: " + err.Error())
	}

	containers, err := d.exec(ctx, log, nil, "docker", "ps", "--all",
		"--filter", "name=^"+container+"$", "--format", "{{.Names}}")
	if err != nil {
		return Result{Log: log.String()}, fmt.Errorf("the listing of containers failed: %w", err)
	}
	volumes, err := d.exec(ctx, log, nil, "docker", "volume", "ls",
		"--filter", "name="+volume, "--format", "{{.Name}}")
	if err != nil {
		return Result{Log: log.String()}, fmt.Errorf("the listing of volumes failed: %w", err)
	}
	var left []string
	if listed(containers, container) {
		left = append(left, "container "+container)
	}
	if listed(volumes, volume) {
		left = append(left, "volume "+volume)
	}
	if len(left) > 0 {
		return Result{Log: log.String()}, fmt.Errorf("still on the host: %s", strings.Join(left, ", "))
	}
	if len(dirs) > 1 {
		return Result{Log: log.String()}, fmt.Errorf("two directories end -db-%s and neither was removed: %s",
			databaseID, strings.Join(dirs, ", "))
	}
	if own != "" {
		if err := os.RemoveAll(own); err != nil {
			return Result{Log: log.String()}, fmt.Errorf("remove %s: %w", own, err)
		}
		log.note("removed " + own)
	}
	return Result{Log: log.String()}, nil
}

// Remove takes one preview's stack and what a deploy left for it off this host: the compose project is brought down
// with its volumes, and then the checkout, the generated directory, the key file and a static application's Dockerfile
// are deleted. The compose project's name is worked out here, from the four checked values of the spec, and never
// taken from the hub; nothing a caller typed reaches docker or a path.
//
// A project that is already gone is success, which is what makes the hub's retry safe. The paths are removed only
// after the project is down, so a failed down leaves the checkout for the next attempt.
func (d *Deployer) Remove(ctx context.Context, spec model.DeploySpec) (Result, error) {
	log := newBuildLog(model.DeploySpec{}, nil)
	switch {
	case !applicationIDPattern.MatchString(spec.ApplicationID):
		return Result{Log: log.String()}, fmt.Errorf("%q is not an application id", spec.ApplicationID)
	case spec.Project == "" || spec.Environment == "" || spec.ApplicationName == "":
		return Result{Log: log.String()}, errors.New("the project, the environment and the application need names")
	case !spec.Kind.Valid():
		return Result{Log: log.String()}, fmt.Errorf("%q is not an application kind", spec.Kind)
	}
	project, err := model.ComposeProject(spec.Project, spec.Environment, spec.ApplicationName, spec.ApplicationID)
	if err != nil {
		return Result{Log: log.String()}, err
	}
	if _, err := d.down(ctx, log, project, ""); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("the stack could not be brought down: %w", err)
	}
	for _, path := range []string{
		filepath.Join(d.root, spec.ApplicationID),
		filepath.Join(d.root, project),
		filepath.Join(d.root, spec.ApplicationID+KeyFileSuffix),
		filepath.Join(d.root, spec.ApplicationID+StaticDockerfileSuffix),
	} {
		if err := os.RemoveAll(path); err != nil {
			return Result{Log: log.String()}, fmt.Errorf("remove %s: %w", path, err)
		}
		log.note("removed " + path)
	}
	return Result{Log: log.String()}, nil
}

// down brings one compose project down with its volumes and orphans. The compose file may be empty, for a project
// whose file is gone, and then compose finds the project by its name alone.
func (d *Deployer) down(ctx context.Context, log *buildLog, project, composeFile string) (string, error) {
	var files []string
	if composeFile != "" {
		files = []string{composeFile}
	}
	return d.compose(ctx, log, project, files, "down", "--volumes", "--remove-orphans")
}

// databaseDirectories lists the directories under the root whose name ends -db-<id> and could have been a compose
// project's.
func (d *Deployer) databaseDirectories(id string) ([]string, error) {
	entries, err := os.ReadDir(d.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", d.root, err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(e.Name(), "-db-"+id) && model.ValidComposeName(e.Name()) {
			dirs = append(dirs, filepath.Join(d.root, e.Name()))
		}
	}
	return dirs, nil
}

// declaresContainer reports whether a compose file holds the line the hub writes for a database's container.
func declaresContainer(composeFile, container string) bool {
	body, err := os.ReadFile(composeFile)
	if err != nil {
		return false
	}
	return strings.Contains(string(body), `container_name: "`+container+`"`)
}

// listed reports whether any line of a listing is exactly name; a filter matches substrings and docker may list more.
func listed(listing, name string) bool {
	for _, line := range strings.Split(listing, "\n") {
		if strings.TrimSpace(line) == name {
			return true
		}
	}
	return false
}
