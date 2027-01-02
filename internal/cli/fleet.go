package cli

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// fleetBatchSize is how many hosts `fleet update` updates at once. Five at a
// time, waiting for each batch to finish before the next starts, is enough
// concurrency to move a fleet along without asking a hub to serve dozens of
// simultaneous release downloads.
const fleetBatchSize = 5

// fleetReportTimeout and fleetPollInterval are package variables, not
// constants, so a test can shorten both rather than waiting out the real
// two-minute window: fleetReportTimeout bounds how long `fleet update`
// waits for one host to report the new version after its agent says the
// swap succeeded -- a host that has not by then either rolled itself back
// already or never will, and either way the next batch should not wait on
// it forever -- and fleetPollInterval is how often it re-checks while it
// waits.
var (
	fleetReportTimeout = 2 * time.Minute
	fleetPollInterval  = 3 * time.Second
)

// runFleet routes `machinator fleet`.
func runFleet(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printFleetUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printFleetUsage(e.stdout)
		return nil
	case "update":
		return runFleetUpdate(ctx, e, args[1:])
	}
	return usagef(func() { printFleetUsage(e.stderr) }, "%q is not a fleet subcommand", args[0])
}

func printFleetUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s fleet update --version V [flags]\n", Program)
	fmt.Fprintf(w, "  %s fleet update --version V --hub URL --token T [--org NAME]\n", Program)
	fmt.Fprintln(w, "      update every online host's agent, five at a time, waiting for each")
	fmt.Fprintln(w, "      batch to report the new version before the next one starts")
}

// runFleetUpdate is `machinator fleet update`: like host update, an HTTP
// client of a running hub rather than a database writer, driving the same
// POST /api/hosts/{host}/update the hub itself exposes. --org is accepted
// for the printed header only -- the API token already names the one
// organization it acts in, and GET /api/hosts already answers with only
// that organization's fleet, so there is nothing left for it to select.
func runFleetUpdate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "fleet update", "--version V [flags]")
	hubURL, token := apiFlags(fs)
	ver := fs.String("version", "", "version to update every online host's agent to, e.g. v0.3.1")
	org := fs.String("org", "", "organization name, for the printed header only")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *hubURL == "" {
		return usagef(fs.Usage, "--hub is required (or MACHINATOR_HUB_URL)")
	}
	if *token == "" {
		return usagef(fs.Usage, "--token is required")
	}
	if *ver == "" {
		return usagef(fs.Usage, "--version is required")
	}

	client := newAPIClient(*hubURL, *token)
	hosts, err := client.listHosts(ctx)
	if err != nil {
		return fmt.Errorf("fleet update: list hosts: %w", err)
	}
	// SSH hosts have no agent to update: self_update is one of the kinds
	// SSH mode refuses outright, with a result naming why, so counting one
	// among "online" here would turn a fleet with even one of them into a
	// failure every time, however many agent hosts confirmed the version.
	var online []model.Host
	var skippedSSH int
	for _, h := range hosts {
		if !h.Online {
			continue
		}
		if h.Mode == model.ModeSSH {
			skippedSSH++
			continue
		}
		online = append(online, h)
	}

	if *org != "" {
		fmt.Fprintf(e.stdout, "updating %d online host(s) in %s to %s, %d at a time\n", len(online), *org, *ver, fleetBatchSize)
	} else {
		fmt.Fprintf(e.stdout, "updating %d online host(s) to %s, %d at a time\n", len(online), *ver, fleetBatchSize)
	}
	if skippedSSH > 0 {
		fmt.Fprintf(e.stdout, "skipped %d SSH host(s): self-update needs the agent\n", skippedSSH)
	}

	failed := 0
	for start := 0; start < len(online); start += fleetBatchSize {
		batch := online[start:min(start+fleetBatchSize, len(online))]
		outcomes := make([]string, len(batch))
		var wg sync.WaitGroup
		for i, h := range batch {
			wg.Add(1)
			go func(i int, h model.Host) {
				defer wg.Done()
				outcomes[i] = updateOneHost(ctx, client, h, *ver)
			}(i, h)
		}
		wg.Wait()
		for i, h := range batch {
			fmt.Fprintf(e.stdout, "%s: %s\n", h.Name, outcomes[i])
			if outcomes[i] != "updated" {
				failed++
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("fleet update: %d of %d host(s) did not confirm the new version", failed, len(online))
	}
	return nil
}

// updateOneHost requests one host's update and waits for it to report the
// new version, the way an operator watching the fleet would rather than
// moving on the moment the agent says it is about to restart.
func updateOneHost(ctx context.Context, client *apiClient, host model.Host, ver string) string {
	res, err := client.updateHost(ctx, host.ID, ver)
	if err != nil {
		return fmt.Sprintf("failed to queue: %v", err)
	}
	if !res.OK {
		return fmt.Sprintf("failed: %s", res.Error)
	}

	deadline := time.Now().Add(fleetReportTimeout)
	want := model.NormalizeVersion(ver)
	for time.Now().Before(deadline) {
		got, err := client.getHost(ctx, host.ID)
		// Normalized: a release binary reports its version bare,
		// with no "v", however ver was spelled when it was requested.
		if err == nil && model.NormalizeVersion(got.Info.AgentVersion) == want {
			return "updated"
		}
		select {
		case <-ctx.Done():
			return "cancelled"
		case <-time.After(fleetPollInterval):
		}
	}
	return "did not report " + ver + " within 2m"
}
