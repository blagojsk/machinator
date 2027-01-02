package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// apiClient is the small HTTP client behind `host update` and `fleet
// update`: the two management commands that must reach a running hub
// instead of its database, because only the hub holds the in-memory command
// queue an agent is actually polling -- there is no row for either of these
// to write. Every other management command opens the database directly and
// works whether or not the hub is running; these two cannot.
type apiClient struct {
	base  string
	token string
	http  *http.Client
}

// updateHTTPTimeout is generous: updateHost's own request blocks on the
// hub's UpdateAgent, which can itself take up to the hub's UpdateTimeout
// (60s by default) waiting for the agent's download and swap to finish.
const updateHTTPTimeout = 90 * time.Second

func newAPIClient(base, token string) *apiClient {
	return &apiClient{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: updateHTTPTimeout}}
}

func (c *apiClient) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

// updateHost calls POST /api/hosts/{host}/update, returning the agent's own
// result -- applied and restarting, or refused before anything changed.
func (c *apiClient) updateHost(ctx context.Context, hostIDOrName, version string) (model.CommandResult, error) {
	body, err := json.Marshal(map[string]string{"version": version})
	if err != nil {
		return model.CommandResult{}, err
	}
	resp, err := c.do(ctx, http.MethodPost, "/api/hosts/"+url.PathEscape(hostIDOrName)+"/update", body)
	if err != nil {
		return model.CommandResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return model.CommandResult{}, apiError(resp)
	}
	var res model.CommandResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return model.CommandResult{}, fmt.Errorf("decode result: %w", err)
	}
	return res, nil
}

// listHosts calls GET /api/hosts.
func (c *apiClient) listHosts(ctx context.Context) ([]model.Host, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/hosts", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	var hosts []model.Host
	if err := json.NewDecoder(resp.Body).Decode(&hosts); err != nil {
		return nil, fmt.Errorf("decode hosts: %w", err)
	}
	return hosts, nil
}

// getHost calls GET /api/hosts/{host}, id or name -- used to poll for the
// version a host's next report carries after an update.
func (c *apiClient) getHost(ctx context.Context, idOrName string) (model.Host, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/hosts/"+url.PathEscape(idOrName), nil)
	if err != nil {
		return model.Host{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return model.Host{}, apiError(resp)
	}
	var host model.Host
	if err := json.NewDecoder(resp.Body).Decode(&host); err != nil {
		return model.Host{}, fmt.Errorf("decode host: %w", err)
	}
	return host, nil
}

// apiError turns a non-200 response into an error naming the status and the
// {"error": "..."} message every endpoint answers with.
func apiError(resp *http.Response) error {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body.Error != "" {
		return fmt.Errorf("%s: %s", resp.Status, body.Error)
	}
	return fmt.Errorf("unexpected status %s", resp.Status)
}

// apiFlags registers --hub and --token, the two flags host update and fleet
// update share.
func apiFlags(fs *flag.FlagSet) (hubURL, token *string) {
	hubURL = fs.String("hub", envOr("MACHINATOR_HUB_URL", ""), "hub base URL (MACHINATOR_HUB_URL)")
	token = fs.String("token", "", "API token with the act scope, from `mach token create`")
	return hubURL, token
}

// runHostUpdate is `machinator host update HOST --version V`. Unlike every
// other host subcommand it reaches the hub over HTTP rather than the
// database directly: the command it asks for only ever exists in the
// running hub's own in-memory queue, and there is no row anywhere for this
// to write to instead.
func runHostUpdate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host update", "HOST --version V [flags]")
	hubURL, token := apiFlags(fs)
	ver := fs.String("version", "", "version to update the agent to, e.g. v0.3.1")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host update takes exactly one host id or name")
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
	res, err := client.updateHost(ctx, rest[0], *ver)
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("host update: agent refused: %s", res.Error)
	}
	fmt.Fprintf(e.stdout, "%s: %s\n", rest[0], res.Output)
	return nil
}
