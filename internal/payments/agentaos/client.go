package agentaos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

const (
	gatewayPath      = "/api/v1/gateway"
	sessionsPath     = gatewayPath + "/sessions"
	paymentLinksPath = gatewayPath + "/payment-links"
	subscriptionPath = gatewayPath + "/subscriptions"
	customersPath    = gatewayPath + "/customers"

	jsonContentType = "application/json"
)

// Client is a client for one AgentaOS organization's gateway API.
//
// Safe for concurrent use; build one and share it. It holds an [http.Client], which is expensive to
// create and safe to reuse.
//
// # Two spellings, and they are not the same one
//
// Request bodies are camelCase. Response bodies are snake_case. That is the server's own asymmetry —
// its DTOs are camelCase and its serialiser snake-cases what it returns — and it is the single easiest
// thing about this API to get wrong, in either direction. The model readers read snake_case; the
// request writers write camelCase; neither transforms the other's convention.
//
// # It does not retry
//
// The SDK retries a 5xx and a network failure with exponential backoff, and this deliberately does
// not. Every POST here creates something — a session, a link, a cancellation — and a library that
// silently repeats a POST whose answer never arrived is a library that double-charges. A failure whose
// outcome is genuinely unknown answers a [payments.ProviderError] with OutcomeUnknown true, and the
// recovery is to ASK what happened, not to send it again.
type Client struct {
	config Config
	http   *http.Client
}

// NewClient is a client for config, over an [http.Client] of its own.
func NewClient(config Config) (*Client, error) {
	return NewClientWith(config, nil)
}

// NewClientWith is a client for config over a caller's [http.Client] — an instrumented one, one with
// a proxy, or a test's.
//
// A nil httpClient is [http.DefaultClient]. The per-request timeout is [Config.Timeout] and is applied
// as a context deadline rather than as the client's own Timeout field, so a caller's own deadline
// still wins when it is the shorter of the two.
func NewClientWith(config Config, httpClient *http.Client) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{config: config.normalised(), http: httpClient}, nil
}

// Config is the configuration this client was built with.
func (c *Client) Config() Config { return c.config }

// ---------------------------------------------------------------- checkouts

// CreateCheckout opens a checkout session, with a fresh idempotency key.
func (c *Client) CreateCheckout(
	ctx context.Context, request CreateCheckoutRequest) (Checkout, error) {
	return c.CreateCheckoutWithKey(ctx, request, "")
}

// CreateCheckoutWithKey opens a checkout session under a caller-chosen idempotency key.
//
// Supply one when a checkout may be retried — a browser refresh on an order page, a queued job that
// runs twice — so the retry resolves to the session the first attempt created rather than a second one
// the buyer might also pay. An empty key is generated.
func (c *Client) CreateCheckoutWithKey(
	ctx context.Context, request CreateCheckoutRequest, idempotencyKey string) (Checkout, error) {
	if err := request.Validate(); err != nil {
		return Checkout{}, err
	}
	body, err := c.post(ctx, sessionsPath, request.toWire().String(), idempotencyKey, "create a checkout")
	if err != nil {
		return Checkout{}, err
	}
	return checkoutFrom(body), nil
}

// RetrieveCheckout is one checkout session by the sessionID its creation returned.
func (c *Client) RetrieveCheckout(ctx context.Context, sessionID string) (Checkout, error) {
	path, err := segment(sessionsPath+"/", sessionID, "sessionId")
	if err != nil {
		return Checkout{}, err
	}
	body, err := c.get(ctx, path, "retrieve a checkout")
	if err != nil {
		return Checkout{}, err
	}
	return checkoutFrom(body), nil
}

// CancelCheckout cancels an open checkout session.
func (c *Client) CancelCheckout(ctx context.Context, sessionID string) (Checkout, error) {
	path, err := segment(sessionsPath+"/", sessionID, "sessionId")
	if err != nil {
		return Checkout{}, err
	}
	body, err := c.post(ctx, path+"/cancel", "", "", "cancel a checkout")
	if err != nil {
		return Checkout{}, err
	}
	return checkoutFrom(body), nil
}

// ---------------------------------------------------------------- payment links

// CreatePaymentLink creates a payment link, with a fresh idempotency key.
func (c *Client) CreatePaymentLink(
	ctx context.Context, request CreatePaymentLinkRequest) (PaymentLink, error) {
	return c.CreatePaymentLinkWithKey(ctx, request, "")
}

// CreatePaymentLinkWithKey creates a payment link under a caller-chosen idempotency key.
func (c *Client) CreatePaymentLinkWithKey(
	ctx context.Context, request CreatePaymentLinkRequest, idempotencyKey string) (PaymentLink, error) {
	if err := request.Validate(); err != nil {
		return PaymentLink{}, err
	}
	body, err := c.post(
		ctx, paymentLinksPath, request.toWire().String(), idempotencyKey, "create a payment link")
	if err != nil {
		return PaymentLink{}, err
	}
	return paymentLinkFrom(body), nil
}

// RetrievePaymentLink is one payment link by id.
func (c *Client) RetrievePaymentLink(ctx context.Context, linkID string) (PaymentLink, error) {
	path, err := segment(paymentLinksPath+"/", linkID, "linkId")
	if err != nil {
		return PaymentLink{}, err
	}
	body, err := c.get(ctx, path, "retrieve a payment link")
	if err != nil {
		return PaymentLink{}, err
	}
	return paymentLinkFrom(body), nil
}

// CancelPaymentLink withdraws a payment link.
//
// A DELETE, where cancelling a CHECKOUT is a POST to a /cancel sub-path. The two are not spelled the
// same way and there is no pattern to infer from one to the other.
func (c *Client) CancelPaymentLink(ctx context.Context, linkID string) (PaymentLink, error) {
	path, err := segment(paymentLinksPath+"/", linkID, "linkId")
	if err != nil {
		return PaymentLink{}, err
	}
	body, err := c.delete(ctx, path, "cancel a payment link")
	if err != nil {
		return PaymentLink{}, err
	}
	return paymentLinkFrom(body), nil
}

// ---------------------------------------------------------------- subscriptions

// ListSubscriptions is one page of subscriptions. There is no endpoint that retrieves a single one.
func (c *Client) ListSubscriptions(
	ctx context.Context, limit, offset int) (Page[Subscription], error) {
	query, err := pageQuery(limit, offset)
	if err != nil {
		return Page[Subscription]{}, err
	}
	body, err := c.get(ctx, subscriptionPath+query, "list subscriptions")
	if err != nil {
		return Page[Subscription]{}, err
	}
	return pageFrom(body, subscriptionFrom)
}

// CancelSubscription cancels a subscription, now or when the paid period runs out.
//
// atPeriodEnd is sent explicitly either way. The SDK defaults it to true when the caller says nothing,
// and a default that decides whether somebody keeps the access they paid for is not one to inherit
// silently.
func (c *Client) CancelSubscription(
	ctx context.Context, subscriptionID string, atPeriodEnd bool) (CancelSubscriptionResult, error) {
	path, err := segment(subscriptionPath+"/", subscriptionID, "subscriptionId")
	if err != nil {
		return CancelSubscriptionResult{}, err
	}
	request := wireObject{{"atPeriodEnd", atPeriodEnd}}
	body, err := c.post(ctx, path+"/cancel", request.String(), "", "cancel a subscription")
	if err != nil {
		return CancelSubscriptionResult{}, err
	}
	return cancelSubscriptionResultFrom(body), nil
}

// ---------------------------------------------------------------- customers

// ListCustomers is one page of the buyers who have paid this organization.
func (c *Client) ListCustomers(ctx context.Context, limit, offset int) (Page[Customer], error) {
	query, err := pageQuery(limit, offset)
	if err != nil {
		return Page[Customer]{}, err
	}
	body, err := c.get(ctx, customersPath+query, "list customers")
	if err != nil {
		return Page[Customer]{}, err
	}
	return pageFrom(body, customerFrom)
}

// ---------------------------------------------------------------- transport

func (c *Client) get(ctx context.Context, path, what string) (map[string]any, error) {
	return c.send(ctx, http.MethodGet, path, "", "", what)
}

func (c *Client) delete(ctx context.Context, path, what string) (map[string]any, error) {
	return c.send(ctx, http.MethodDelete, path, "", "", what)
}

// post sends a POST, generating an idempotency key when the caller supplied none. A retried checkout
// that creates a second payable session is the failure that header exists to prevent.
func (c *Client) post(
	ctx context.Context, path, body, idempotencyKey, what string) (map[string]any, error) {
	if strings.TrimSpace(idempotencyKey) == "" {
		key, err := randomIdempotencyKey()
		if err != nil {
			return nil, &payments.ProviderError{
				Message:  "could not generate an idempotency key to " + what + ": " + err.Error(),
				Provider: ProviderID,
				Code:     "idempotency_key_unavailable",
				Cause:    err,
			}
		}
		idempotencyKey = key
	}
	return c.send(ctx, http.MethodPost, path, body, idempotencyKey, what)
}

func (c *Client) send(
	ctx context.Context, method, path, body, idempotencyKey, what string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, c.config.Timeout)
	defer cancel()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.config.BaseURL+path, reader)
	if err != nil {
		return nil, &payments.ProviderError{
			Message:  "could not build the request to " + what + ": " + err.Error(),
			Provider: ProviderID,
			Code:     "malformed_request",
			Cause:    err,
		}
	}
	request.Header.Set("accept", jsonContentType)
	request.Header.Set(c.config.AuthMode().HeaderName(), c.config.AuthHeaderValue())
	if idempotencyKey != "" {
		request.Header.Set("idempotency-key", idempotencyKey)
	}
	if body != "" {
		// content-type is set only where there is a body: the SDK sets it on nothing else, and a GET
		// carrying one is a difference from what the server has been tested against.
		request.Header.Set("content-type", jsonContentType)
	}

	response, err := c.http.Do(request)
	if err != nil {
		return nil, transportFailure(err, what)
	}
	defer response.Body.Close()

	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, transportFailure(err, what)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, refusal(response, string(raw), what)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string]any{}, nil
	}
	parsed, err := parseObject(string(raw))
	if err != nil {
		return nil, &payments.ProviderError{
			Message: "AgentaOS answered the request to " + what +
				" with a body that is not a JSON object: " + err.Error(),
			Provider: ProviderID,
			Code:     "malformed_response",
			Cause:    err,
		}
	}
	return parsed, nil
}

// transportFailure is every way the call can fail without the provider stating an outcome.
//
// All three are OutcomeUnknown: the request may have been processed and the answer lost. A cancelled
// context is Go's InterruptedException, and it is no more conclusive than a timeout — the server does
// not learn that the caller stopped listening.
func transportFailure(err error, what string) error {
	message, code := "could not reach AgentaOS to "+what, "network_error"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		message, code = "timed out trying to "+what, "timeout_error"
	case errors.Is(err, context.Canceled):
		message, code = "was interrupted trying to "+what, "interrupted"
	}
	return &payments.ProviderError{
		Message: "AgentaOS " + message + ". The request may still have been processed — ask what" +
			" happened rather than sending it again.",
		Provider: ProviderID,
		Code:     code,
		Unknown:  true,
		Cause:    err,
	}
}

// refusal is a non-2xx, in the provider's own words where it gave any.
func refusal(response *http.Response, raw, what string) error {
	body := errorBody(raw)
	message := jsonString(body, "message")
	if message == "" {
		// The server's own words, then its "error" field, then ours. The SDK replaces a 404's message
		// with a fixed sentence of its own; keeping what the server said loses nothing and can name the
		// resource it could not find.
		message = jsonString(body, "error")
	}
	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf(
			"AgentaOS refused the request to %s with HTTP %d", what, response.StatusCode)
	}
	detail := &strings.Builder{}
	detail.WriteString(message)
	if response.StatusCode == http.StatusBadRequest {
		for _, failure := range jsonObjects(body, "errors") {
			fmt.Fprintf(detail, " [%s: %s]", jsonString(failure, "field"), jsonString(failure, "message"))
		}
	}
	if response.StatusCode == http.StatusTooManyRequests {
		if after := response.Header.Get("retry-after"); after != "" {
			fmt.Fprintf(detail, " (retry after %ss)", after)
		}
	}
	if requestID := response.Header.Get("x-request-id"); requestID != "" {
		fmt.Fprintf(detail, " (request %s)", requestID)
	}
	return &payments.ProviderError{
		Message:  detail.String(),
		Provider: ProviderID,
		Code:     codeFor(response.StatusCode),
	}
}

// errorBody reads an error body, answering an empty document for one that is not JSON — a proxy's
// HTML or an empty 502. The status still maps.
func errorBody(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	parsed, err := parseObject(raw)
	if err != nil {
		return map[string]any{}
	}
	return parsed
}

func codeFor(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "validation_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "idempotency_error"
	case http.StatusTooManyRequests:
		return "rate_limit"
	default:
		if status >= 500 {
			return "api_error"
		}
		return "unknown_error"
	}
}

func pageQuery(limit, offset int) (string, error) {
	if limit < 1 || limit > 100 {
		return "", fmt.Errorf("%w: limit must be between 1 and 100, got %d", ErrInvalidRequest, limit)
	}
	if offset < 0 {
		return "", fmt.Errorf("%w: offset must not be negative, got %d", ErrInvalidRequest, offset)
	}
	return "?limit=" + strconv.Itoa(limit) + "&offset=" + strconv.Itoa(offset), nil
}

// segment appends one percent-encoded path segment to prefix.
//
// Encoded, not concatenated: an identifier carrying a slash or a question mark would otherwise change
// which endpoint is called rather than which resource.
func segment(prefix, value, name string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%w: %s must not be blank", ErrInvalidRequest, name)
	}
	return prefix + url.PathEscape(value), nil
}

// randomIdempotencyKey is a version-4 UUID, which is the shape the SDK sends.
func randomIdempotencyKey() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	text := hex.EncodeToString(bytes[:])
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:], nil
}
