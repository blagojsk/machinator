package agentaos

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// cfgtestJWT is a three-part dotted session token, distinct from the one in harness_test.go so this
// file constructs its own configs without depending on that one's shape.
const cfgtestJWT = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl"

// cfgtestWithBaseURL sets BaseURL directly, bypassing NewConfigAt's own validation, so Validate can be
// asked about a base URL no constructor would let through.
func cfgtestWithBaseURL(config Config, baseURL string) Config {
	config.BaseURL = baseURL
	return config
}

func TestConfigADashboardKeyTravelsAsXApiKey(t *testing.T) {
	tests := []struct{ name, key string }{
		{"a live key", "sk_live_abc"},
		{"a test key", "sk_test_abc"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config, err := NewConfig(test.key)
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			if config.AuthMode() != AuthAPIKey {
				t.Errorf("AuthMode() = %v, want %v", config.AuthMode(), AuthAPIKey)
			}
			if got := config.AuthMode().HeaderName(); got != "x-api-key" {
				t.Errorf("HeaderName() = %q, want %q", got, "x-api-key")
			}
			if got := config.AuthHeaderValue(); got != test.key {
				t.Errorf("AuthHeaderValue() = %q, want %q", got, test.key)
			}
		})
	}
}

func TestConfigASessionTokenTravelsAsABearerAuthorization(t *testing.T) {
	config, err := NewConfig(cfgtestJWT)
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if config.AuthMode() != AuthJWT {
		t.Errorf("AuthMode() = %v, want %v", config.AuthMode(), AuthJWT)
	}
	if got := config.AuthMode().HeaderName(); got != "authorization" {
		t.Errorf("HeaderName() = %q, want %q", got, "authorization")
	}
	if got := config.AuthHeaderValue(); got != "Bearer "+cfgtestJWT {
		t.Errorf("AuthHeaderValue() = %q, want %q", got, "Bearer "+cfgtestJWT)
	}
}

func TestConfigATokenWithAnEmptyThirdSegmentIsStillAJWT(t *testing.T) {
	// JavaScript's split('.') keeps the trailing empty part, and the SDK counts three. A token this
	// refused but the SDK accepted would be an integration that works everywhere except here.
	config, err := NewConfig("header.payload.")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if config.AuthMode() != AuthJWT {
		t.Errorf("AuthMode() = %v, want %v", config.AuthMode(), AuthJWT)
	}
}

func TestConfigRefusesAKeyThatIsNeitherAtConstruction(t *testing.T) {
	tests := []string{"pk_live_abc", "abc", "a.b", "a.b.c.d", "sk_abc", "SK_LIVE_abc"}
	for _, key := range tests {
		t.Run(key, func(t *testing.T) {
			_, err := NewConfig(key)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("error %v is not an ErrInvalidConfig", err)
			}
			for _, want := range []string{"sk_live_", "sk_test_", "JWT"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("message %q does not contain %q", err.Error(), want)
				}
			}
		})
	}
}

func TestConfigRefusesABlankOrEmptyKey(t *testing.T) {
	tests := []struct{ name, key string }{
		{"blank", "  "},
		{"empty", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewConfig(test.key)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("error %v is not an ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), "apiKey must not be blank") {
				t.Errorf("message %q does not contain %q", err.Error(), "apiKey must not be blank")
			}
		})
	}
}

func TestConfigDefaultsToTheOnlyHostAgentaOsPublishes(t *testing.T) {
	config, err := NewConfig("sk_test_abc")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if config.BaseURL != ProductionBaseURL {
		t.Errorf("BaseURL = %q, want %q", config.BaseURL, ProductionBaseURL)
	}
	if DefaultWebhookTolerance != 300*time.Second {
		t.Errorf("DefaultWebhookTolerance = %v, want %v", DefaultWebhookTolerance, 300*time.Second)
	}
	if DefaultPageSize != 100 {
		t.Errorf("DefaultPageSize = %d, want %d", DefaultPageSize, 100)
	}
}

func TestConfigNewConfigAtStripsATrailingSlashSoPathsDoNotDouble(t *testing.T) {
	config, err := NewConfigAt("http://localhost:8080/", "sk_test_abc")
	if err != nil {
		t.Fatalf("NewConfigAt: %v", err)
	}
	if config.BaseURL != "http://localhost:8080" {
		t.Errorf("BaseURL = %q, want %q", config.BaseURL, "http://localhost:8080")
	}
}

func TestConfigVerifiesWebhooksOnlyWithASecret(t *testing.T) {
	tests := []struct {
		name   string
		secret string
		want   bool
	}{
		{"no secret at all", "", false},
		{"a blank secret", "  ", false},
		{"a real secret", "whsec_x", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config, err := NewConfig("sk_test_abc")
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			config = config.WithWebhookSecret(test.secret)
			if got := config.VerifiesWebhooks(); got != test.want {
				t.Errorf("VerifiesWebhooks() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestConfigCarriesEveryOverrideThrough(t *testing.T) {
	base, err := NewConfig("sk_test_abc")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	config := base.
		WithWebhookSecret("whsec_x").
		WithTimeout(5 * time.Second).
		WithWebhookTolerance(60 * time.Second).
		WithPageSize(25)

	if config.WebhookSecret != "whsec_x" {
		t.Errorf("WebhookSecret = %q, want %q", config.WebhookSecret, "whsec_x")
	}
	if config.Timeout != 5*time.Second {
		t.Errorf("Timeout = %v, want %v", config.Timeout, 5*time.Second)
	}
	if config.WebhookTolerance != 60*time.Second {
		t.Errorf("WebhookTolerance = %v, want %v", config.WebhookTolerance, 60*time.Second)
	}
	if config.PageSize != 25 {
		t.Errorf("PageSize = %d, want %d", config.PageSize, 25)
	}
}

func TestConfigValidateRefusesNonsensicalValues(t *testing.T) {
	base, err := NewConfig("sk_test_abc")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	tests := []struct {
		name    string
		config  Config
		message string
	}{
		{"a zero timeout", base.WithTimeout(0), "timeout must be positive"},
		{"a negative timeout", base.WithTimeout(-time.Second), "timeout must be positive"},
		{"a negative tolerance", base.WithWebhookTolerance(-time.Second), "webhookTolerance"},
		{"a page size of zero", base.WithPageSize(0), "pageSize"},
		{"a page size of 101", base.WithPageSize(101), "pageSize"},
		{"a blank base URL", cfgtestWithBaseURL(base, "  "), "baseUrl must not be blank"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.config.Validate()
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("error %v is not an ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), test.message) {
				t.Errorf("message %q does not contain %q", err.Error(), test.message)
			}
		})
	}
}
