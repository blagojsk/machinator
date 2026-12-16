package web

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The dashboard's runtime settings and tasks: the common fields of one
// service's settings as a form on the projects page, and each application's
// tasks listed with a button to run one now. Both go through exactly the
// Service calls the API's own handlers use, behind the same requireOperator
// gate the deploy buttons sit behind.

// serviceSettingsRow is one service's settings as the page shows them,
// already flattened so the template only places what this decided.
type serviceSettingsRow struct {
	Service     string
	Restart     model.RestartPolicy
	CPUs        string
	Memory      string
	Ports       string
	Volumes     string
	Labels      string
	Healthcheck string
}

// taskRow is one scheduled task as the page shows it.
type taskRow struct {
	ID       string
	Name     string
	Service  string
	Schedule string
	Command  string
	Enabled  bool
	Status   model.TaskStatus
	Output   string
}

// settingsRows flattens an application's settings into the page's rows.
func settingsRows(s model.RuntimeSettings) []serviceSettingsRow {
	rows := make([]serviceSettingsRow, 0, len(s.Services))
	for _, name := range s.ServiceNames() {
		svc := s.Services[name]
		row := serviceSettingsRow{
			Service: name,
			Restart: svc.Restart,
			Ports:   strings.Join(svc.Ports, "\n"),
			Volumes: strings.Join(svc.Volumes, "\n"),
			Labels:  strings.Join(labelLines(svc.Labels), "\n"),
		}
		if svc.CPUs > 0 {
			row.CPUs = strconv.FormatFloat(svc.CPUs, 'f', -1, 64)
		}
		if svc.Memory > 0 {
			row.Memory = strconv.FormatUint(svc.Memory, 10)
		}
		if svc.Healthcheck != nil {
			row.Healthcheck = strings.Join(svc.Healthcheck.Test, " ")
		}
		rows = append(rows, row)
	}
	return rows
}

// labelLines renders a service's labels one "key=value" per line, in the
// order [model.RuntimeSettings] itself walks maps, so the form a page draws
// is the same every time it is drawn.
func labelLines(labels map[string]string) []string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+labels[k])
	}
	return lines
}

// taskRows is one application's tasks as the page shows them.
func taskRows(tasks []model.ApplicationTask) []taskRow {
	rows := make([]taskRow, 0, len(tasks))
	for _, t := range tasks {
		rows = append(rows, taskRow{
			ID:       t.ID,
			Name:     t.Name,
			Service:  t.Service,
			Schedule: t.Schedule,
			Command:  strings.Join(t.Argv, " "),
			Enabled:  t.Enabled,
			Status:   t.LastStatus,
			Output:   t.LastOutput,
		})
	}
	return rows
}

// handleApplicationSettings serves POST "/applications/{id}/settings": the
// common fields of one service, merged into whatever the application already
// holds for its other services.
func (s *server) handleApplicationSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	app, err := s.svc.Application(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "application")
			return
		}
		s.serverError(w, err)
		return
	}
	service := strings.TrimSpace(r.FormValue("service"))
	if service == "" {
		http.Error(w, "a service name is required", http.StatusBadRequest)
		return
	}
	settings := app.Settings
	if settings.Services == nil {
		settings.Services = map[string]model.ServiceSettings{}
	}
	if r.FormValue("remove") != "" {
		delete(settings.Services, service)
	} else {
		updated, err := serviceSettingsFromForm(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Extra is not on this form: it is the escape hatch for compose keys
		// the schema does not model, set through the API or the CLI, and a
		// page that cannot show it must not be able to erase it either.
		updated.Extra = settings.Services[service].Extra
		settings.Services[service] = updated
	}
	if _, err := s.svc.SetApplicationSettings(ctx, principal, app, settings); err != nil {
		if errors.Is(err, model.ErrInvalidSettings) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// serviceSettingsFromForm reads the common fields off the form. The three
// list fields are one entry per line: a label's value may hold a comma and a
// volume may hold a colon, so the separator is the one character none of them
// can contain.
func serviceSettingsFromForm(r *http.Request) (model.ServiceSettings, error) {
	out := model.ServiceSettings{
		Restart: model.RestartPolicy(strings.TrimSpace(r.FormValue("restart"))),
		Ports:   formLines(r.FormValue("ports")),
		Volumes: formLines(r.FormValue("volumes")),
	}
	if cpus := strings.TrimSpace(r.FormValue("cpus")); cpus != "" {
		parsed, err := strconv.ParseFloat(cpus, 64)
		if err != nil {
			return model.ServiceSettings{}, errors.New("cpus must be a number, e.g. 0.5")
		}
		out.CPUs = parsed
	}
	if memory := strings.TrimSpace(r.FormValue("memory")); memory != "" {
		parsed, err := strconv.ParseUint(memory, 10, 64)
		if err != nil {
			return model.ServiceSettings{}, errors.New("memory must be a number of bytes")
		}
		out.Memory = parsed
	}
	for _, line := range formLines(r.FormValue("labels")) {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return model.ServiceSettings{}, errors.New("each label is key=value, one per line")
		}
		if out.Labels == nil {
			out.Labels = map[string]string{}
		}
		out.Labels[strings.TrimSpace(key)] = value
	}
	if test := formFields(r.FormValue("healthcheck")); len(test) > 0 {
		out.Healthcheck = &model.Healthcheck{Test: test}
	}
	return out, nil
}

// handleRunApplicationTask serves POST "/applications/{id}/tasks/{task}/run".
// It redirects to the event log rather than back to the projects page,
// because that is where the run's own output landed: a task's event carries
// what it printed.
func (s *server) handleRunApplicationTask(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	app, err := s.svc.Application(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "application")
			return
		}
		s.serverError(w, err)
		return
	}
	task, err := s.svc.ApplicationTask(ctx, principal, app, r.PathValue("task"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "task")
			return
		}
		s.serverError(w, err)
		return
	}
	if _, err := s.svc.RunApplicationTask(ctx, principal, app, task); err != nil {
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/events", http.StatusSeeOther)
}

// formLines splits a textarea into its non-empty, trimmed lines.
func formLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// formFields splits a health check's argv on whitespace. It is the one field
// on the form whose value is a command, and splitting it here rather than
// sending it as a string is what keeps a shell out of it: each field is one
// argument, and nothing is ever re-joined.
func formFields(s string) []string {
	return strings.Fields(s)
}
