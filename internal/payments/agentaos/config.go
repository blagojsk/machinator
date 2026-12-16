package agentaos

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// AuthMode says which header carries the credential, decided by the shape of the key itself.
//
// AgentaOS issues two kinds. A dashboard API key goes in a header of its own; the CLI's session token
// is a JWT and goes in authorization. The SDK detects which from the string rather than asking, and so
// does this — a caller pasting a key from one place or the other should not also have to know which
// header it belongs in.
type AuthMode string

const (
	// AuthAPIKey is a dashboard key, sk_live_… or sk_test_…, sent as x-api-key.
	AuthAPIKey AuthMode = "API_KEY"
	// AuthJWT is a three-part dotted session token, sent as authorization: Bearer ….
	AuthJWT AuthMode = "JWT"
)

// HeaderName is the header this mode's credential travels in.
func (m AuthMode) HeaderName() string {
	if m == AuthJWT {
		return "authorization"
	}
	return "x-api-key"
}

// HeaderValue is the header value for key: the key itself, or "Bearer " and the token.
func (m AuthMode) HeaderValue(key string) string {
	if m == AuthJWT {
		return "Bearer " + key
	}
	return key
}

const (
	livePrefix = "sk_live_"
	testPrefix = "sk_test_"
)

// ProductionBaseURL is the only host AgentaOS publishes; live and test keys both go here.
const ProductionBaseURL = "https://api.agentaos.ai"

// DefaultWebhookTolerance is the SDK's own default, and the window a signed webhook timestamp must
// fall inside.
const DefaultWebhookTolerance = 300 * time.Second

// DefaultPageSize is how many rows a list request asks for.
//
// An explicit limit on every list, never the server's own default, because there is no agreement on
// what that default is; 100 is the documented maximum, which is what a reconcile paging through
// subscriptions wants.
//
// Provisional: The SDK's types.ts documents ListParams.limit as "1-100, default 10" while
// packages/pay/README.md documents default 20 for the same calls and the wallet CLI defaults to 10 —
// three statements, no way to tell which the server applies, so this never relies on it.
const DefaultPageSize = 100

const defaultTimeout = 30 * time.Second

// ErrInvalidConfig is the class of every refusal [NewConfig] and [Config.Validate] state.
var ErrInvalidConfig = errors.New("invalid agentaos configuration")

// Config is everything the client and the webhook verifier need to reach one AgentaOS organization.
//
// WebhookSecret may be empty: an integration that only creates checkouts and polls never receives a
// webhook, and demanding a secret it has no use for would be a startup failure with no cause. A
// provider asked to handle a webhook without one refuses the request rather than reading it.
//
// There is no sandbox host. AgentaOS uses the same [ProductionBaseURL] for live and test keys and
// distinguishes them by the key prefix alone, so BaseURL is an override for a local stub or a staging
// deployment rather than an environment switch.
//
// Build one with [NewConfig] or [NewConfigAt]: both validate the key's shape and strip a trailing
// slash from the base URL, which is what the Java record's compact constructor does.
type Config struct {
	// BaseURL is the API root WITHOUT the version segment — that lives in each resource path.
	BaseURL string
	// APIKey is an sk_live_/sk_test_ key, or a three-part JWT session token.
	APIKey string
	// WebhookSecret is the whsec_… secret webhooks are signed with, or empty.
	WebhookSecret string
	// Timeout is the per-request timeout.
	Timeout time.Duration
	// WebhookTolerance is how far a webhook's signed timestamp may be from now, in either direction.
	WebhookTolerance time.Duration
	// PageSize is how many rows to ask a list endpoint for, 1–100.
	PageSize int
}

// NewConfig is the published host, with no webhook secret.
func NewConfig(apiKey string) (Config, error) {
	return NewConfigAt(ProductionBaseURL, apiKey)
}

// NewConfigAt is another host — a local stub, or a staging deployment.
func NewConfigAt(baseURL, apiKey string) (Config, error) {
	config := Config{
		BaseURL:          baseURL,
		APIKey:           apiKey,
		Timeout:          defaultTimeout,
		WebhookTolerance: DefaultWebhookTolerance,
		PageSize:         DefaultPageSize,
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	return config.normalised(), nil
}

// WithWebhookSecret is this configuration able to verify webhooks.
func (c Config) WithWebhookSecret(secret string) Config {
	c.WebhookSecret = secret
	return c
}

// WithTimeout is this configuration with another per-request timeout.
func (c Config) WithTimeout(timeout time.Duration) Config {
	c.Timeout = timeout
	return c
}

// WithWebhookTolerance is this configuration with another signature-timestamp window.
func (c Config) WithWebhookTolerance(tolerance time.Duration) Config {
	c.WebhookTolerance = tolerance
	return c
}

// WithPageSize is this configuration asking list endpoints for another number of rows.
func (c Config) WithPageSize(pageSize int) Config {
	c.PageSize = pageSize
	return c
}

// AuthMode is which header [Config.APIKey] belongs in, from the shape of the key.
func (c Config) AuthMode() AuthMode {
	mode, _ := detectAuthMode(c.APIKey)
	return mode
}

// AuthHeaderValue is the value for [AuthMode.HeaderName], ready to set.
func (c Config) AuthHeaderValue() string {
	return c.AuthMode().HeaderValue(c.APIKey)
}

// VerifiesWebhooks reports whether webhooks can be verified at all — false when no secret was
// configured.
func (c Config) VerifiesWebhooks() bool {
	return strings.TrimSpace(c.WebhookSecret) != ""
}

// Validate reports whether this configuration could reach AgentaOS.
func (c Config) Validate() error {
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("%w: baseUrl must not be blank", ErrInvalidConfig)
	}
	if strings.TrimSpace(c.APIKey) == "" {
		return fmt.Errorf("%w: apiKey must not be blank", ErrInvalidConfig)
	}
	if _, ok := detectAuthMode(c.APIKey); !ok {
		return fmt.Errorf(
			"%w: invalid API key format. Must start with %s or %s, or be a three-part dotted JWT"+
				" session token", ErrInvalidConfig, livePrefix, testPrefix)
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("%w: timeout must be positive", ErrInvalidConfig)
	}
	if c.WebhookTolerance < 0 {
		return fmt.Errorf("%w: webhookTolerance must not be negative", ErrInvalidConfig)
	}
	if c.PageSize < 1 || c.PageSize > 100 {
		return fmt.Errorf("%w: pageSize must be between 1 and 100, got %d", ErrInvalidConfig, c.PageSize)
	}
	return nil
}

// normalised strips a trailing slash from the base URL. A trailing slash would build
// "//api/v1/gateway/sessions", which some routers answer with a redirect this client does not follow
// and others with a 404 pointing nowhere near the cause.
func (c Config) normalised() Config {
	c.BaseURL = strings.TrimSuffix(c.BaseURL, "/")
	return c
}

// detectAuthMode reads the key's shape, exactly as the SDK does.
func detectAuthMode(key string) (AuthMode, bool) {
	if strings.HasPrefix(key, livePrefix) || strings.HasPrefix(key, testPrefix) {
		return AuthAPIKey, true
	}
	// strings.Split keeps the trailing empty segment, so "header.payload." counts as three parts
	// exactly as JavaScript's split('.') does. Matching the SDK matters more here than tightening it:
	// a token this refuses that the SDK accepts is an integration that works everywhere but here.
	if strings.Contains(key, ".") && len(strings.Split(key, ".")) == 3 {
		return AuthJWT, true
	}
	return AuthAPIKey, false
}
