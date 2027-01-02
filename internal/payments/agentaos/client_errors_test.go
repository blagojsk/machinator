package agentaos

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

const linkURI = "/api/v1/gateway/payment-links/pl_9d3"

// providerError is the SPI failure a call answered with, or a fatal when it answered something else.
func providerError(t *testing.T, err error) *payments.ProviderError {
	t.Helper()
	if err == nil {
		t.Fatal("want a failure, got none")
	}
	var failure *payments.ProviderError
	if !errors.As(err, &failure) {
		t.Fatalf("want a *payments.ProviderError, got %T: %v", err, err)
	}
	if failure.ProviderID() != ProviderID {
		t.Errorf("provider = %q, want %q", failure.ProviderID(), ProviderID)
	}
	return failure
}

func TestEveryStatusMapsToTheProvidersOwnCode(t *testing.T) {
	tests := []struct {
		status int
		code   string
	}{
		{http.StatusBadRequest, "validation_error"},
		{http.StatusUnauthorized, "authentication_error"},
		{http.StatusForbidden, "permission_error"},
		{http.StatusNotFound, "not_found"},
		{http.StatusConflict, "idempotency_error"},
		{http.StatusTooManyRequests, "rate_limit"},
		{http.StatusInternalServerError, "api_error"},
		{http.StatusServiceUnavailable, "api_error"},
		{http.StatusTeapot, "unknown_error"},
	}
	for _, test := range tests {
		t.Run(test.code, func(t *testing.T) {
			g := newGateway(t)
			g.stubJSON(linkURI, test.status, `{"message":"nope"}`)

			_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

			failure := providerError(t, err)
			if failure.Code != test.code {
				t.Errorf("code = %q, want %q", failure.Code, test.code)
			}
			if !strings.Contains(failure.Error(), "nope") {
				t.Errorf("message %q does not carry the server's own words", failure.Error())
			}
			if failure.OutcomeUnknown() {
				t.Error("outcomeUnknown = true; a refusal the provider stated moved no money")
			}
		})
	}
}

func TestARefusalCarriesEverythingTheServerSaidAboutIt(t *testing.T) {
	t.Run("every field a 400 complained about", func(t *testing.T) {
		g := newGateway(t)
		g.stubJSON(linkURI, http.StatusBadRequest, fixture(t, "error-validation.json"))

		_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

		message := providerError(t, err).Error()
		for _, want := range []string{
			"amount is required",
			"[amount: must be a positive number]",
			"[currency: must be EUR or USD]",
		} {
			if !strings.Contains(message, want) {
				t.Errorf("message %q does not contain %q", message, want)
			}
		}
	})

	t.Run("the error field when there is no message field", func(t *testing.T) {
		g := newGateway(t)
		g.stubJSON(linkURI, http.StatusForbidden, fixture(t, "error-fallback.json"))

		_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

		if message := providerError(t, err).Error(); !strings.Contains(message, "organization suspended") {
			t.Errorf("message = %q", message)
		}
	})

	t.Run("our own words when the body says nothing", func(t *testing.T) {
		g := newGateway(t)
		g.stubJSON(linkURI, http.StatusNotFound, "{}")

		_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

		want := "refused the request to retrieve a payment link with HTTP 404"
		if message := providerError(t, err).Error(); !strings.Contains(message, want) {
			t.Errorf("message = %q, want it to contain %q", message, want)
		}
	})

	t.Run("an error body that is not JSON at all", func(t *testing.T) {
		g := newGateway(t)
		g.stubJSON(linkURI, http.StatusBadGateway, "<html>Bad Gateway</html>")

		_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

		failure := providerError(t, err)
		if failure.Code != "api_error" {
			t.Errorf("code = %q, want api_error", failure.Code)
		}
		if !strings.Contains(failure.Error(), "HTTP 502") {
			t.Errorf("message = %q", failure.Error())
		}
	})

	t.Run("the retry-after and the request id", func(t *testing.T) {
		g := newGateway(t)
		g.stubWith(linkURI, stub{
			status:  http.StatusTooManyRequests,
			body:    `{"message":"slow down"}`,
			headers: map[string]string{"retry-after": "30", "x-request-id": "req_88"},
		})

		_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

		failure := providerError(t, err)
		if failure.Code != "rate_limit" {
			t.Errorf("code = %q, want rate_limit", failure.Code)
		}
		for _, want := range []string{"(retry after 30s)", "(request req_88)"} {
			if !strings.Contains(failure.Error(), want) {
				t.Errorf("message %q does not contain %q", failure.Error(), want)
			}
		}
	})
}

func TestTheClientDoesNotRetryAServerError(t *testing.T) {
	g := newGateway(t)
	g.stubJSON(linkURI, http.StatusInternalServerError, `{"message":"boom"}`)

	_, _ = g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

	// The SDK retries a 5xx twice with backoff. A library that repeats a request whose answer never
	// arrived is a library that charges twice, so this asks once and says what it does not know.
	if got := len(g.requests()); got != 1 {
		t.Errorf("%d requests were sent, want exactly one", got)
	}
}

func TestAFailureWithNoStatedOutcomeSaysSo(t *testing.T) {
	t.Run("a timeout", func(t *testing.T) {
		g := newGateway(t)
		g.stubWith(linkURI, stub{
			status: http.StatusOK,
			body:   fixture(t, "payment-link.json"),
			delay:  2 * time.Second,
		})
		client := clientFor(t, g.config(t).WithTimeout(200*time.Millisecond))

		_, err := client.RetrievePaymentLink(context.Background(), "pl_9d3")

		failure := providerError(t, err)
		if failure.Code != "timeout_error" {
			t.Errorf("code = %q, want timeout_error", failure.Code)
		}
		if !failure.OutcomeUnknown() {
			t.Error("outcomeUnknown = false; a timeout is an absence of news, not a failure")
		}
		if !strings.Contains(failure.Error(), "ask what happened rather than sending it again") {
			t.Errorf("message = %q", failure.Error())
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Error("the transport failure did not travel underneath, so errors.Is cannot see it")
		}
	})

	t.Run("an unreachable host", func(t *testing.T) {
		config, err := NewConfigAt("http://127.0.0.1:1", testAPIKey)
		if err != nil {
			t.Fatalf("NewConfigAt: %v", err)
		}

		_, err = clientFor(t, config).RetrievePaymentLink(context.Background(), "pl_9d3")

		failure := providerError(t, err)
		if failure.Code != "network_error" {
			t.Errorf("code = %q, want network_error", failure.Code)
		}
		if !failure.OutcomeUnknown() {
			t.Error("outcomeUnknown = false")
		}
	})

	t.Run("a cancelled context", func(t *testing.T) {
		g := newGateway(t)
		g.stubWith(linkURI, stub{
			status: http.StatusOK,
			body:   fixture(t, "payment-link.json"),
			delay:  2 * time.Second,
		})
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		defer cancel()

		_, err := g.client(t).RetrievePaymentLink(ctx, "pl_9d3")

		failure := providerError(t, err)
		if failure.Code != "interrupted" {
			t.Errorf("code = %q, want interrupted", failure.Code)
		}
		if !failure.OutcomeUnknown() {
			t.Error("outcomeUnknown = false; the server never learns the caller stopped listening")
		}
	})
}

func TestASuccessfulResponseIsReadOrRefusedWhole(t *testing.T) {
	t.Run("a body that is not a JSON object is refused rather than half read", func(t *testing.T) {
		g := newGateway(t)
		g.stubJSON(linkURI, http.StatusOK, "[1,2,3]")

		_, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")

		failure := providerError(t, err)
		if failure.Code != "malformed_response" {
			t.Errorf("code = %q, want malformed_response", failure.Code)
		}
		if failure.OutcomeUnknown() {
			t.Error("outcomeUnknown = true; the provider answered, it just answered nonsense")
		}
	})

	t.Run("an empty body on a success is an empty document", func(t *testing.T) {
		g := newGateway(t)
		g.stubJSON(linkURI, http.StatusNoContent, "")

		link, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")
		if err != nil {
			t.Fatalf("RetrievePaymentLink: %v", err)
		}
		if link.ID != "" {
			t.Errorf("id = %q, want it empty", link.ID)
		}
	})
}

func TestASessionTokenTravelsAsABearerHeaderInstead(t *testing.T) {
	g := newGateway(t)
	g.stubOK(linkURI, fixture(t, "payment-link.json"))
	config, err := NewConfigAt(g.server.URL, testJWT)
	if err != nil {
		t.Fatalf("NewConfigAt: %v", err)
	}

	if _, err := clientFor(t, config).RetrievePaymentLink(context.Background(), "pl_9d3"); err != nil {
		t.Fatalf("RetrievePaymentLink: %v", err)
	}

	request := g.only(t)
	if got := request.header.Get("authorization"); got != "Bearer "+testJWT {
		t.Errorf("authorization = %q", got)
	}
	if got := request.header.Get("x-api-key"); got != "" {
		t.Errorf("x-api-key = %q, want it absent", got)
	}
}
