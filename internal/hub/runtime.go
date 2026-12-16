package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/blagojsk/machinator/internal/model"
)

// An application's runtime settings. Reading them is reading the
// application -- they travel on it, so ResolveApplication is the whole of the
// read and there is no method here for it. Writing them is its own call.
//
// There is no partial write, here or in the store -- a patch would have to
// invent a way to say "leave the ports alone" that differs from "no ports",
// and an application's settings are small enough to send whole.

// SetApplicationSettings replaces an application's runtime settings and
// records who changed them. The settings are validated before the write, so
// a port that does not parse is refused here rather than on a host in the
// middle of a deploy.
//
// Nothing is deployed by this: the settings reach a host with the next
// deploy, which is what writes the override beside the compose file.
func (s *Service) SetApplicationSettings(ctx context.Context, p model.Principal, app model.Application,
	settings model.RuntimeSettings) (model.Application, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return model.Application{}, err
	}
	if err := settings.Validate(); err != nil {
		return model.Application{}, err
	}
	updated, err := s.org(p).SetApplicationSettings(ctx, app.ID, settings)
	if err != nil {
		return model.Application{}, err
	}
	s.action(ctx, p, app.Name, fmt.Sprintf("runtime settings of %s set by %s: %s",
		app.Name, p.Actor(), settingsSummary(settings)))
	return s.withApplicationHealth(ctx, p, updated, nil)
}

// settingsSummary is what the action event says the settings became: the
// services they now name, or that there are none left. The settings
// themselves are on the application and the event log is not where a whole
// object belongs.
func settingsSummary(settings model.RuntimeSettings) string {
	names := settings.ServiceNames()
	if len(names) == 0 {
		return "no settings"
	}
	return strings.Join(names, ", ")
}
