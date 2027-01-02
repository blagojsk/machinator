package cli

import "github.com/blagojsk/machinator/internal/hub"

// refuseAct is the door of every command that would act without asking a hub, which refuses by itself. It comes before
// the command reads its input, opens the database or calls a provider.
func refuseAct() error { return hub.ErrMonitorOnly }
