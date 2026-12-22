package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/blagojsk/machinator/internal/model"
)

// CloudflareBaseURL is the production Cloudflare API's base URL. A test
// passes a httptest server's URL to [NewCloudflare] instead.
const CloudflareBaseURL = "https://api.cloudflare.com/client/v4"

// cloudflareDomain is the name every tunnel answers to inside Cloudflare's
// own network. A DNS record for a served hostname is a CNAME onto
// "<tunnel id>." + this, which is how a request reaches the connector.
const cloudflareDomain = "cfargotunnel.com"

// cloudflareClient is [Provider] over Cloudflare's API: POST and DELETE
// /accounts/{account}/cfd_tunnel, GET .../{id}/token, PUT
// .../{id}/configurations, and the zone's own DNS records, all
// bearer-authenticated with the account token.
type cloudflareClient struct {
	baseURL   string
	accountID string
	zoneID    string
	token     string
	hc        *http.Client
	log       *slog.Logger
}

// NewCloudflare returns a [Provider] over Cloudflare's API at baseURL, using
// the account, zone and token cfg carries. A nil hc means
// [http.DefaultClient]; a nil log means nothing is logged.
//
// log is taken rather than reached for so that what this package writes is
// testable: every line names a method and a path and never a token, a request
// body or a response body, and a test drives that with a handler of its own.
func NewCloudflare(baseURL string, cfg model.TunnelCredentialConfig, hc *http.Client, log *slog.Logger) Provider {
	if hc == nil {
		hc = http.DefaultClient
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &cloudflareClient{
		baseURL:   baseURL,
		accountID: cfg.AccountID,
		zoneID:    cfg.ZoneID,
		token:     cfg.APIToken,
		hc:        hc,
		log:       log,
	}
}

// cloudflareEnvelope is the shape every Cloudflare response carries: the
// result, and the errors that explain a failure. Result is left as raw JSON
// so one envelope serves an object, a string and a list alike.
type cloudflareEnvelope struct {
	Success bool            `json:"success"`
	Errors  []cloudflareErr `json:"errors"`
	Result  json.RawMessage `json:"result"`
}

// cloudflareErr is one entry of that errors array.
type cloudflareErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// cloudflareTunnel is the tunnel object a create answers with. The token is
// on it in recent API versions and absent in older ones, which is why
// CreateTunnel asks for it separately when it is missing rather than
// depending on either.
type cloudflareTunnel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

// cloudflareDNSRecord is the one DNS shape this package reads back: enough to
// tell an existing record from a missing one and to correct it.
type cloudflareDNSRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
}

// cloudflareIngress is one rule of a tunnel's configuration on the wire. The
// last rule of a valid configuration matches everything and names no
// hostname, which is what the catch-all below is.
type cloudflareIngress struct {
	Hostname string `json:"hostname,omitempty"`
	Service  string `json:"service"`
}

// cloudflareErrorMessage reads the one field of an error body this package
// shows a caller. A body that does not parse -- a proxy's own HTML error
// page, say -- becomes a generic message rather than a decode failure, since
// a provider failure that could not be understood should still read as a
// provider failure.
func cloudflareErrorMessage(body []byte) string {
	var env cloudflareEnvelope
	if err := json.Unmarshal(body, &env); err != nil || len(env.Errors) == 0 || env.Errors[0].Message == "" {
		return "cloudflare: request failed"
	}
	return env.Errors[0].Message
}

// do sends one request and unmarshals the envelope's result into out. It
// logs the method and the path and nothing else: the request body carries the
// account token's own privileges and the response body carries a connector
// token, and neither belongs anywhere a person reads casually.
func (c *cloudflareClient) do(ctx context.Context, method, path string, body, out any) error {
	c.log.Debug("hub: cloudflare request", "method", method, "path", path)

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("tunnel: encode request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("tunnel: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("tunnel: request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("tunnel: read response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return &Error{Provider: "cloudflare", Status: resp.StatusCode, Message: cloudflareErrorMessage(respBody)}
	}
	var env cloudflareEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return cloudflareUnreadable(resp.StatusCode, "cloudflare: unreadable response")
	}
	// A 200 that says success false is Cloudflare's own way of refusing, and
	// it is as much a failure as a 4xx: reading the result out of one would
	// give a caller an empty tunnel and no reason why.
	if !env.Success {
		return &Error{Provider: "cloudflare", Status: resp.StatusCode, Message: cloudflareErrorMessage(respBody)}
	}
	if out == nil || len(env.Result) == 0 {
		return nil
	}
	// The decode error is dropped: it may quote what it stopped at, and a result may be a tunnel's token.
	if err := json.Unmarshal(env.Result, out); err != nil {
		return cloudflareUnreadable(resp.StatusCode, "cloudflare: unreadable response")
	}
	return nil
}

func cloudflareUnreadable(status int, message string) error {
	return &Error{Provider: "cloudflare", Status: status, Message: message, Unreadable: true}
}

// accountPath is the account-scoped prefix every tunnel call hangs off.
func (c *cloudflareClient) accountPath() string {
	return "/accounts/" + url.PathEscape(c.accountID) + "/cfd_tunnel"
}

// zonePath is the zone-scoped prefix every DNS call hangs off.
func (c *cloudflareClient) zonePath() string {
	return "/zones/" + url.PathEscape(c.zoneID) + "/dns_records"
}

// CreateTunnel sends POST /accounts/{account}/cfd_tunnel and returns the
// tunnel with the token its connector runs against.
//
// config_src is "cloudflare": the ingress lives at Cloudflare and the host
// holds no configuration file of its own, which is what lets SetIngress
// change what a tunnel serves without touching the host at all.
func (c *cloudflareClient) CreateTunnel(ctx context.Context, name string) (Tunnel, error) {
	var created cloudflareTunnel
	body := map[string]any{"name": name, "config_src": "cloudflare"}
	if err := c.do(ctx, http.MethodPost, c.accountPath(), body, &created); err != nil {
		return Tunnel{}, err
	}
	if created.ID == "" {
		return Tunnel{}, cloudflareUnreadable(http.StatusOK, "cloudflare: the tunnel has no id")
	}
	token := created.Token
	if token == "" {
		read, err := c.TunnelToken(ctx, created.ID)
		if err != nil {
			return Tunnel{}, err
		}
		token = read
	}
	return Tunnel{ID: created.ID, Name: created.Name, Token: token}, nil
}

// TunnelToken sends GET /accounts/{account}/cfd_tunnel/{id}/token, whose
// result is the token itself as a bare JSON string.
func (c *cloudflareClient) TunnelToken(ctx context.Context, id string) (string, error) {
	var token string
	if err := c.do(ctx, http.MethodGet, c.accountPath()+"/"+url.PathEscape(id)+"/token", nil, &token); err != nil {
		return "", err
	}
	if token == "" {
		return "", cloudflareUnreadable(http.StatusOK, "cloudflare: the tunnel has no token")
	}
	return token, nil
}

// SetIngress sends PUT /accounts/{account}/cfd_tunnel/{id}/configurations
// with the whole rule set, ending in the catch-all a valid configuration
// needs: a request for a hostname this tunnel does not serve is answered 404
// by Cloudflare rather than reaching the host at all.
func (c *cloudflareClient) SetIngress(ctx context.Context, id string, ingress []Ingress) error {
	rules := make([]cloudflareIngress, 0, len(ingress)+1)
	for _, in := range ingress {
		rules = append(rules, cloudflareIngress(in))
	}
	rules = append(rules, cloudflareIngress{Service: "http_status:404"})
	body := map[string]any{"config": map[string]any{"ingress": rules}}
	return c.do(ctx, http.MethodPut, c.accountPath()+"/"+url.PathEscape(id)+"/configurations", body, nil)
}

// SetDNS points every hostname at the tunnel with a proxied CNAME onto
// "<tunnel id>.cfargotunnel.com", correcting a record that already exists
// rather than adding a second one for the same name.
func (c *cloudflareClient) SetDNS(ctx context.Context, id string, hostnames []string) error {
	content := id + "." + cloudflareDomain
	for _, hostname := range hostnames {
		existing, err := c.dnsRecord(ctx, hostname)
		if err != nil {
			return err
		}
		body := map[string]any{
			"type":    "CNAME",
			"name":    hostname,
			"content": content,
			"proxied": true,
		}
		if existing.ID == "" {
			if err := c.do(ctx, http.MethodPost, c.zonePath(), body, nil); err != nil {
				return err
			}
			continue
		}
		if existing.Type == "CNAME" && existing.Content == content {
			continue
		}
		if err := c.do(ctx, http.MethodPatch, c.zonePath()+"/"+url.PathEscape(existing.ID), body, nil); err != nil {
			return err
		}
	}
	return nil
}

// DeleteDNS removes the record for every hostname. One that is already gone
// is skipped rather than failed: the call is asked to reach a state, and that
// is the state.
func (c *cloudflareClient) DeleteDNS(ctx context.Context, hostnames []string) error {
	for _, hostname := range hostnames {
		existing, err := c.dnsRecord(ctx, hostname)
		if err != nil {
			return err
		}
		if existing.ID == "" {
			continue
		}
		if err := c.do(ctx, http.MethodDelete, c.zonePath()+"/"+url.PathEscape(existing.ID), nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// DeleteTunnel sends DELETE /accounts/{account}/cfd_tunnel/{id}.
func (c *cloudflareClient) DeleteTunnel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, c.accountPath()+"/"+url.PathEscape(id), nil, nil)
}

// dnsRecord reads the zone's record for one name, answering a zero value when
// there is none. The name is a query parameter and never a path segment, so a
// hostname reaches the URL escaped and cannot be read as another path.
func (c *cloudflareClient) dnsRecord(ctx context.Context, hostname string) (cloudflareDNSRecord, error) {
	query := url.Values{"name": {hostname}}
	var records []cloudflareDNSRecord
	if err := c.do(ctx, http.MethodGet, c.zonePath()+"?"+query.Encode(), nil, &records); err != nil {
		return cloudflareDNSRecord{}, err
	}
	for _, r := range records {
		if r.Name == hostname {
			return r, nil
		}
	}
	return cloudflareDNSRecord{}, nil
}
