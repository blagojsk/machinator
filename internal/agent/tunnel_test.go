package agent

import (
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestTimeoutForConfigureTunnel checks that a configure_tunnel is bounded by
// tunnelTimeout rather than the 25-second commandTimeout: the first one on a
// host pulls a connector image, which the hub is deliberately not waiting on
// inside a request. A configure_relay writes one file and gets the ordinary
// bound.
func TestTimeoutForConfigureTunnel(t *testing.T) {
	if got, want := timeoutFor(model.ConfigureTunnel), tunnelTimeout; got != want {
		t.Errorf("timeoutFor(ConfigureTunnel) = %s, want tunnelTimeout %s", got, want)
	}
	if timeoutFor(model.ConfigureTunnel) == commandTimeout {
		t.Error("configure_tunnel must not use the 25-second command timeout")
	}
	if got, want := timeoutFor(model.ConfigureRelay), commandTimeout; got != want {
		t.Errorf("timeoutFor(ConfigureRelay) = %s, want commandTimeout %s", got, want)
	}
}
