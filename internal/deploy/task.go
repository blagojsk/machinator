package deploy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/blagojsk/machinator/internal/model"
)

// A task runs inside an application's own container and nowhere else. The
// invocation is always `docker compose -p <project> -f <files> exec -T
// <service> <argv...>`: there is no branch here that reaches the host's
// shell, no branch that takes a command from anywhere but the spec the hub
// built out of a stored task, and every element of the argv travels to the
// Runner as a value of its own.
//
// What may be run is decided when the task is written down, not when it is
// called; this file is only the last check before it runs.

// RunTask runs one of the application's stored tasks in the service it
// names, and returns the command's combined stdout and stderr.
//
// It refuses before running anything: a compose project name that is not
// one, a service name that is not one, an argv that could not be a command,
// and an application that has never been deployed on this host and therefore
// has no compose project to reach into.
func (d *Deployer) RunTask(ctx context.Context, spec model.TaskSpec) (string, error) {
	project, err := model.ComposeProject(spec.Project, spec.Environment, spec.ApplicationName, spec.ApplicationID)
	if err != nil {
		return "", err
	}
	service := spec.Service
	if service == "" {
		// An image application has exactly one service, named after the
		// application itself -- see prepareImage.
		service = spec.ApplicationName
	}
	if !model.ValidServiceName(service) {
		return "", fmt.Errorf("service %q is not a compose service name", service)
	}
	if err := model.ValidArgv(spec.Argv); err != nil {
		return "", fmt.Errorf("task %q: %w", spec.Name, err)
	}
	files, err := d.applicationFiles(spec)
	if err != nil {
		return "", err
	}

	log := &buildLog{}
	// -T because there is no terminal on either end of this: the agent is a
	// service and the output goes into a command result.
	args := append([]string{"exec", "-T", service}, spec.Argv...)
	out, err := d.compose(ctx, log, project, files, args...)
	return out, err
}

// applicationFiles are the compose files an already-deployed application is
// addressed by: the one the deploy checked out or generated, and the
// settings override beside it when there is one. A rollback's own override
// is deliberately not among them -- it pins images, which says nothing about
// which container a task runs in.
func (d *Deployer) applicationFiles(spec model.TaskSpec) ([]string, error) {
	if !model.ValidApplicationID(spec.ApplicationID) {
		return nil, fmt.Errorf("application id %q is not an id", spec.ApplicationID)
	}
	dir := filepath.Join(d.root, spec.ApplicationID)
	path := model.DefaultComposePath
	if spec.Kind == model.KindCompose {
		path = spec.Source.Path
		if !model.ValidRepositoryPath(path) {
			return nil, fmt.Errorf("compose file %q is not a path inside the repository", path)
		}
	}
	composePath := filepath.Join(dir, filepath.FromSlash(path))
	if _, err := os.Stat(composePath); err != nil {
		return nil, fmt.Errorf("%s is not deployed on this host: no compose file at %s",
			spec.ApplicationName, composePath)
	}
	files := []string{composePath}
	settings := filepath.Join(filepath.Dir(composePath), SettingsFile)
	if _, err := os.Stat(settings); err == nil {
		files = append(files, settings)
	}
	return files, nil
}
