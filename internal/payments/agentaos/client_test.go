package agentaos

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

const (
	sessionsURI = "/api/v1/gateway/sessions"
	linksURI    = "/api/v1/gateway/payment-links"
	subsURI     = "/api/v1/gateway/subscriptions"
)

// uuidShape is what a generated idempotency key looks like: the version-4 UUID the SDK sends.
var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestCreateCheckoutPostsACamelCaseBodyToTheSessionsPath(t *testing.T) {
	tests := []struct {
		name    string
		request func() CreateCheckoutRequest
		want    string
	}{
		{
			name: "every field a hosted checkout normally carries",
			request: func() CreateCheckoutRequest {
				request := CheckoutForAmount(payments.MustMoney("29.99", "EUR"))
				request.Description = "A thing"
				request.BuyerEmail = "buyer@example.com"
				request.BuyerName = "A Buyer"
				request.BuyerCountry = "MK"
				request.Metadata = map[string]string{"merchantReference": "order-4471"}
				request.WebhookURL = "https://shop.example/hooks/agentaos"
				request.SuccessURL = "https://shop.example/thanks"
				request.CancelURL = "https://shop.example/cart"
				request.ExpiresIn = 1800
				request.SupportedNetworks = []string{"eip155:8453"}
				request.DueDate = time.Date(2026, time.September, 30, 0, 0, 0, 0, time.UTC)
				return request
			},
			want: `{"amount":29.99,"currency":"EUR","description":"A thing",` +
				`"buyerEmail":"buyer@example.com","buyerName":"A Buyer","buyerCountry":"MK",` +
				`"metadata":{"merchantReference":"order-4471"},` +
				`"webhookUrl":"https://shop.example/hooks/agentaos",` +
				`"successUrl":"https://shop.example/thanks",` +
				`"cancelUrl":"https://shop.example/cart","expiresIn":1800,` +
				`"supportedNetworks":["eip155:8453"],"dueDate":"2026-09-30"}`,
		},
		{
			// sellerMode is server-derived, and a 2.0.0 gateway answers 400 when a client sends it.
			name:    "a session against a link, which carries everything else itself",
			request: func() CreateCheckoutRequest { return CheckoutForLink("pl_9d3") },
			want:    `{"linkId":"pl_9d3"}`,
		},
		{
			name: "the optional fields the common case leaves out",
			request: func() CreateCheckoutRequest {
				request := CheckoutForLink("pl_9d3")
				request.TaxRateID = "tr_18"
				request.BuyerCompany = "Example DOO"
				request.BuyerAddress = "Example Street 1, Springfield"
				request.BuyerVAT = "MK4030000000000"
				request.AmountOverride = "9.50"
				return request
			},
			want: `{"linkId":"pl_9d3","taxRateId":"tr_18","buyerCompany":"Example DOO",` +
				`"buyerAddress":"Example Street 1, Springfield","buyerVat":"MK4030000000000",` +
				`"amountOverride":9.50}`,
		},
		{
			// An exponent is a legitimate way to write 950 and must not reach the wire as one.
			name: "an amount override written with an exponent",
			request: func() CreateCheckoutRequest {
				request := CheckoutForLink("pl_9d3")
				request.AmountOverride = "9.5e2"
				return request
			},
			want: `{"linkId":"pl_9d3","amountOverride":950}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)
			g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))

			if _, err := g.client(t).CreateCheckout(context.Background(), test.request()); err != nil {
				t.Fatalf("CreateCheckout: %v", err)
			}

			request := g.only(t)
			if request.method != http.MethodPost {
				t.Errorf("method = %s, want POST", request.method)
			}
			if request.uri != sessionsURI {
				t.Errorf("uri = %s, want %s", request.uri, sessionsURI)
			}
			if request.body != test.want {
				t.Errorf("body =\n%s\nwant\n%s", request.body, test.want)
			}
		})
	}
}

func TestPostsCarryAnIdempotencyKeyAndGetsDoNot(t *testing.T) {
	t.Run("a generated key and a JSON content type", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))

		if _, err := g.client(t).CreateCheckout(context.Background(), CheckoutForLink("pl_9d3")); err != nil {
			t.Fatalf("CreateCheckout: %v", err)
		}

		request := g.only(t)
		assertCommonHeaders(t, request)
		if got := request.header.Get("content-type"); got != jsonContentType {
			t.Errorf("content-type = %q, want %q", got, jsonContentType)
		}
		if got := request.header.Get("idempotency-key"); !uuidShape.MatchString(got) {
			t.Errorf("idempotency-key = %q, want a version-4 UUID", got)
		}
	})

	t.Run("a caller-supplied key is sent as given", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))

		_, err := g.client(t).CreateCheckoutWithKey(
			context.Background(), CheckoutForLink("pl_9d3"), "order-4471")
		if err != nil {
			t.Fatalf("CreateCheckoutWithKey: %v", err)
		}

		if got := g.only(t).header.Get("idempotency-key"); got != "order-4471" {
			t.Errorf("idempotency-key = %q, want order-4471", got)
		}
	})

	t.Run("two calls with no key get two different generated ones", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))
		client := g.client(t)

		for range 2 {
			if _, err := client.CreateCheckout(context.Background(), CheckoutForLink("pl_9d3")); err != nil {
				t.Fatalf("CreateCheckout: %v", err)
			}
		}

		requests := g.requests()
		if len(requests) != 2 {
			t.Fatalf("want two requests, got %d", len(requests))
		}
		first, second := requests[0].header.Get("idempotency-key"), requests[1].header.Get("idempotency-key")
		if first == second {
			t.Errorf("both requests carried the key %q; a retry must not resolve to the other call", first)
		}
	})

	t.Run("a GET carries neither a key nor a content type", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(sessionsURI+"/cs_live_9Kq2m4", fixture(t, "checkout-created.json"))

		checkout, err := g.client(t).RetrieveCheckout(context.Background(), "cs_live_9Kq2m4")
		if err != nil {
			t.Fatalf("RetrieveCheckout: %v", err)
		}
		if checkout.SessionID != "cs_live_9Kq2m4" {
			t.Errorf("sessionId = %q", checkout.SessionID)
		}

		request := g.only(t)
		if request.method != http.MethodGet {
			t.Errorf("method = %s, want GET", request.method)
		}
		assertCommonHeaders(t, request)
		// The SDK sets content-type on a POST with a body and on nothing else.
		if got := request.header.Get("content-type"); got != "" {
			t.Errorf("content-type = %q, want it absent", got)
		}
		if got := request.header.Get("idempotency-key"); got != "" {
			t.Errorf("idempotency-key = %q, want it absent", got)
		}
	})
}

func TestCheckoutReadsItsResponseAsSnakeCase(t *testing.T) {
	g := newGateway(t)
	g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))

	checkout, err := g.client(t).CreateCheckout(
		context.Background(), CheckoutForAmount(payments.MustMoney("29.99", "EUR")))
	if err != nil {
		t.Fatalf("CreateCheckout: %v", err)
	}

	strings := []struct{ name, got, want string }{
		{"id", checkout.ID, "chk_01J8Z2Q7T4"},
		{"sessionId", checkout.SessionID, "cs_live_9Kq2m4"},
		{"orgId", checkout.OrgID, "org_7fc1"},
		{"paymentLinkId", checkout.PaymentLinkID, ""},
		{"checkoutUrl", checkout.CheckoutURL, "https://pay.agentaos.ai/c/cs_live_9Kq2m4"},
		{"x402Url", checkout.X402URL, "https://api.agentaos.ai/x402/cs_live_9Kq2m4"},
		{"currency", checkout.Currency, "EUR"},
		{"successUrl", checkout.SuccessURL, "https://shop.example/thanks"},
		{"cancelUrl", checkout.CancelURL, "https://shop.example/cart"},
		{"invoiceId", checkout.InvoiceID, ""},
	}
	for _, field := range strings {
		t.Run(field.name, func(t *testing.T) {
			if field.got != field.want {
				t.Errorf("%s = %q, want %q", field.name, field.got, field.want)
			}
		})
	}
	t.Run("the enums and the amount", func(t *testing.T) {
		if checkout.Status != CheckoutStatusOpen {
			t.Errorf("status = %q, want open", checkout.Status)
		}
		if checkout.SellerMode != SellerModeMOR {
			t.Errorf("sellerMode = %q, want mor", checkout.SellerMode)
		}
		wantMoney(t, checkout.AmountOverride, "29.99", "EUR")
		if checkout.Metadata["merchantReference"] != "order-4471" {
			t.Errorf("metadata = %v", checkout.Metadata)
		}
	})
	t.Run("the timestamps", func(t *testing.T) {
		wantTime(t, checkout.ExpiresAt, "2026-09-04T13:30:00Z")
		wantTime(t, checkout.CreatedAt, "2026-09-04T13:00:00Z")
		wantTime(t, checkout.UpdatedAt, "2026-09-04T13:00:00Z")
	})
	t.Run("the machine-payment entry point", func(t *testing.T) {
		url, present := checkout.MachinePayment()
		if !present || url != "https://api.agentaos.ai/x402/cs_live_9Kq2m4" {
			t.Errorf("MachinePayment() = %q, %v", url, present)
		}
	})
}

func TestCancelCheckoutPostsToACancelSubPathWithNoBody(t *testing.T) {
	g := newGateway(t)
	g.stubOK(sessionsURI+"/cs_live_9Kq2m4/cancel", fixture(t, "checkout-cancelled.json"))

	cancelled, err := g.client(t).CancelCheckout(context.Background(), "cs_live_9Kq2m4")
	if err != nil {
		t.Fatalf("CancelCheckout: %v", err)
	}

	if cancelled.Status != CheckoutStatusCancelled {
		t.Errorf("status = %q, want cancelled", cancelled.Status)
	}
	if cancelled.SellerMode != SellerModeCrypto {
		t.Errorf("sellerMode = %q, want crypto", cancelled.SellerMode)
	}
	if cancelled.AmountOverride != nil {
		t.Errorf("amountOverride = %v, want none", cancelled.AmountOverride)
	}
	if url, present := cancelled.MachinePayment(); present {
		t.Errorf("MachinePayment() = %q, want none", url)
	}

	request := g.only(t)
	if request.method != http.MethodPost {
		t.Errorf("method = %s, want POST", request.method)
	}
	if request.body != "" {
		t.Errorf("body = %q, want it empty", request.body)
	}
	if got := request.header.Get("content-type"); got != "" {
		t.Errorf("content-type = %q, want it absent on a body-less POST", got)
	}
	if got := request.header.Get("idempotency-key"); got == "" {
		t.Error("idempotency-key is absent; every POST carries one")
	}
}

func TestAnIdentifierIsEncodedRatherThanLettingItChangeTheEndpoint(t *testing.T) {
	g := newGateway(t)
	g.stubOK(sessionsURI+"/cs%20live%2Fadmin", fixture(t, "checkout-created.json"))

	if _, err := g.client(t).RetrieveCheckout(context.Background(), "cs live/admin"); err != nil {
		t.Fatalf("RetrieveCheckout: %v", err)
	}

	if want := sessionsURI + "/cs%20live%2Fadmin"; g.only(t).uri != want {
		t.Errorf("uri = %s, want %s", g.only(t).uri, want)
	}
}

func TestABlankIdentifierIsRefusedBeforeARequestIsBuilt(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client) error
	}{
		{"retrieve a checkout", func(c *Client) error {
			_, err := c.RetrieveCheckout(context.Background(), " ")
			return err
		}},
		{"cancel a checkout", func(c *Client) error {
			_, err := c.CancelCheckout(context.Background(), "")
			return err
		}},
		{"retrieve a payment link", func(c *Client) error {
			_, err := c.RetrievePaymentLink(context.Background(), "  ")
			return err
		}},
		{"cancel a payment link", func(c *Client) error {
			_, err := c.CancelPaymentLink(context.Background(), "")
			return err
		}},
		{"cancel a subscription", func(c *Client) error {
			_, err := c.CancelSubscription(context.Background(), " ", true)
			return err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)

			err := test.call(g.client(t))

			if !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("error = %v, want an ErrInvalidRequest", err)
			}
			if got := len(g.requests()); got != 0 {
				t.Errorf("%d requests were sent; a blank identifier must not reach the wire", got)
			}
		})
	}
}

func TestCheckoutRequestsAreRefusedBeforeTheyAreSent(t *testing.T) {
	tests := []struct {
		name    string
		request CreateCheckoutRequest
	}{
		{"neither a link nor an amount", CreateCheckoutRequest{}},
		{"an expiry below the window AgentaOS accepts", func() CreateCheckoutRequest {
			request := CheckoutForLink("pl_9d3")
			request.ExpiresIn = MinExpiresInSeconds - 1
			return request
		}()},
		{"an expiry above it", func() CreateCheckoutRequest {
			request := CheckoutForLink("pl_9d3")
			request.ExpiresIn = MaxExpiresInSeconds + 1
			return request
		}()},
		{"an amount override that is not a decimal at all", func() CreateCheckoutRequest {
			request := CheckoutForLink("pl_9d3")
			request.AmountOverride = "nine fifty"
			return request
		}()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)

			_, err := g.client(t).CreateCheckout(context.Background(), test.request)

			if !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("error = %v, want an ErrInvalidRequest", err)
			}
			if got := len(g.requests()); got != 0 {
				t.Errorf("%d requests were sent, want none", got)
			}
		})
	}
}

func TestCreatePaymentLinkPostsACamelCaseBody(t *testing.T) {
	g := newGateway(t)
	g.stubOK(linksURI, fixture(t, "payment-link.json"))

	request := SubscriptionLink(payments.MustMoney("19.99", "EUR"), BillingMonth)
	request.Name = "Pro"
	request.Description = "Pro plan"
	request.ImageURL = "https://cdn.example/pro.png"
	request.WebhookURL = "https://shop.example/hooks/agentaos"
	request.SuccessURL = "https://shop.example/thanks"
	request.CancelURL = "https://shop.example/cart"
	request.Metadata = map[string]string{"tier": "pro"}
	request.ExpiresAt = time.Date(2026, time.December, 31, 23, 59, 0, 0, time.UTC)
	request.TaxRateID = "tr_18"
	request.CheckoutFields = []CheckoutField{TextCheckoutField("vat", "VAT number")}
	request.TrialPeriodDays = 14

	if _, err := g.client(t).CreatePaymentLink(context.Background(), request); err != nil {
		t.Fatalf("CreatePaymentLink: %v", err)
	}

	want := `{"amount":19.99,"currency":"EUR","description":"Pro plan","name":"Pro",` +
		`"imageUrl":"https://cdn.example/pro.png",` +
		`"webhookUrl":"https://shop.example/hooks/agentaos",` +
		`"successUrl":"https://shop.example/thanks",` +
		`"cancelUrl":"https://shop.example/cart","metadata":{"tier":"pro"},` +
		`"expiresAt":"2026-12-31T23:59:00Z","taxRateId":"tr_18",` +
		`"checkoutFields":[{"key":"vat","label":"VAT number","type":"text","required":true}],` +
		`"type":"subscription","billingInterval":"month","trialPeriodDays":14}`
	sent := g.only(t)
	if sent.method != http.MethodPost {
		t.Errorf("method = %s, want POST", sent.method)
	}
	if sent.uri != linksURI {
		t.Errorf("uri = %s, want %s", sent.uri, linksURI)
	}
	if sent.body != want {
		t.Errorf("body =\n%s\nwant\n%s", sent.body, want)
	}
	if sent.header.Get("idempotency-key") == "" {
		t.Error("idempotency-key is absent")
	}
}

func TestPaymentLinkReadsItsResponseAsSnakeCase(t *testing.T) {
	g := newGateway(t)
	g.stubOK(linksURI, fixture(t, "payment-link.json"))

	link, err := g.client(t).CreatePaymentLinkWithKey(
		context.Background(), OneTimeLink(payments.MustMoney("19.99", "EUR")), "seed-1")
	if err != nil {
		t.Fatalf("CreatePaymentLinkWithKey: %v", err)
	}

	t.Run("the scalar fields", func(t *testing.T) {
		if link.ID != "pl_9d3" || link.OrgID != "org_7fc1" {
			t.Errorf("id/orgId = %q/%q", link.ID, link.OrgID)
		}
		wantMoney(t, link.Amount, "19.99", "EUR")
		if link.Status != PaymentLinkStatusActive {
			t.Errorf("status = %q", link.Status)
		}
		if link.SellerMode != SellerModeMOR {
			t.Errorf("sellerMode = %q", link.SellerMode)
		}
		if link.Type != LinkTypeSubscription {
			t.Errorf("type = %q", link.Type)
		}
		if link.BillingInterval != BillingMonth {
			t.Errorf("billingInterval = %q", link.BillingInterval)
		}
		if link.TrialPeriodDays == nil || *link.TrialPeriodDays != 14 {
			t.Errorf("trialPeriodDays = %v", link.TrialPeriodDays)
		}
		if link.PaymentCount == nil || *link.PaymentCount != 42 {
			t.Errorf("paymentCount = %v", link.PaymentCount)
		}
		if link.ImageURL != "https://cdn.example/pro.png" || link.TaxRateID != "tr_18" {
			t.Errorf("imageUrl/taxRateId = %q/%q", link.ImageURL, link.TaxRateID)
		}
		if !link.ExpiresAt.IsZero() {
			t.Errorf("expiresAt = %s, want it unset", link.ExpiresAt)
		}
		wantTime(t, link.CreatedAt, "2026-08-01T09:00:00Z")
		wantTime(t, link.UpdatedAt, "2026-08-20T09:00:00Z")
		if link.Metadata["tier"] != "pro" {
			t.Errorf("metadata = %v", link.Metadata)
		}
	})

	t.Run("as the SPI's plan", func(t *testing.T) {
		if plan := link.AsPlan(); plan.Ref != "pl_9d3" || plan.DisplayName() != "Pro" {
			t.Errorf("AsPlan() = %+v", plan)
		}
	})

	t.Run("the checkout fields", func(t *testing.T) {
		if len(link.CheckoutFields) != 2 {
			t.Fatalf("want two checkout fields, got %d", len(link.CheckoutFields))
		}
		first, last := link.CheckoutFields[0], link.CheckoutFields[1]
		if first.Type != CheckoutFieldText || first.Required {
			t.Errorf("first field = %+v", first)
		}
		if last.Type != CheckoutFieldSelect {
			t.Errorf("last field type = %q", last.Type)
		}
		if len(last.Options) != 2 || last.Options[0] != "1-10" || last.Options[1] != "11-50" {
			t.Errorf("options = %v", last.Options)
		}
	})

	if got := g.only(t).header.Get("idempotency-key"); got != "seed-1" {
		t.Errorf("idempotency-key = %q, want seed-1", got)
	}
}

func TestRetrieveAndCancelAPaymentLink(t *testing.T) {
	t.Run("retrieve is a GET", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(linksURI+"/pl_9d3", fixture(t, "payment-link.json"))

		link, err := g.client(t).RetrievePaymentLink(context.Background(), "pl_9d3")
		if err != nil {
			t.Fatalf("RetrievePaymentLink: %v", err)
		}
		if link.ID != "pl_9d3" {
			t.Errorf("id = %q", link.ID)
		}
		if g.only(t).method != http.MethodGet {
			t.Errorf("method = %s, want GET", g.only(t).method)
		}
	})

	t.Run("cancel is a DELETE here where a checkout's cancel is a POST", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(linksURI+"/pl_9d3", fixture(t, "payment-link-cancelled.json"))

		cancelled, err := g.client(t).CancelPaymentLink(context.Background(), "pl_9d3")
		if err != nil {
			t.Fatalf("CancelPaymentLink: %v", err)
		}

		if cancelled.Status != PaymentLinkStatusCancelled {
			t.Errorf("status = %q", cancelled.Status)
		}
		if len(cancelled.CheckoutFields) != 0 {
			t.Errorf("checkoutFields = %v, want none", cancelled.CheckoutFields)
		}
		if cancelled.TrialPeriodDays != nil {
			t.Errorf("trialPeriodDays = %v, want none", cancelled.TrialPeriodDays)
		}

		request := g.only(t)
		if request.method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", request.method)
		}
		if request.uri != linksURI+"/pl_9d3" {
			t.Errorf("uri = %s", request.uri)
		}
		if got := request.header.Get("idempotency-key"); got != "" {
			t.Errorf("idempotency-key = %q, want it absent on a DELETE", got)
		}
		if got := request.header.Get("content-type"); got != "" {
			t.Errorf("content-type = %q, want it absent", got)
		}
	})
}

func TestPaymentLinkRequestsAreRefusedBeforeTheyAreSent(t *testing.T) {
	tests := []struct {
		name    string
		request CreatePaymentLinkRequest
	}{
		{"no price at all", CreatePaymentLinkRequest{}},
		{"a subscription link with no billing interval", func() CreatePaymentLinkRequest {
			request := OneTimeLink(payments.MustMoney("1.00", "EUR"))
			request.Type = LinkTypeSubscription
			return request
		}()},
		{"a trial longer than AgentaOS accepts", func() CreatePaymentLinkRequest {
			request := OneTimeLink(payments.MustMoney("1.00", "EUR"))
			request.TrialPeriodDays = MaxTrialDays + 1
			return request
		}()},
		{"a negative trial", func() CreatePaymentLinkRequest {
			request := OneTimeLink(payments.MustMoney("1.00", "EUR"))
			request.TrialPeriodDays = -1
			return request
		}()},
		{"a checkout field with no key", func() CreatePaymentLinkRequest {
			request := OneTimeLink(payments.MustMoney("1.00", "EUR"))
			request.CheckoutFields = []CheckoutField{{Key: " ", Label: "l"}}
			return request
		}()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)

			_, err := g.client(t).CreatePaymentLink(context.Background(), test.request)

			if !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("error = %v, want an ErrInvalidRequest", err)
			}
			if got := len(g.requests()); got != 0 {
				t.Errorf("%d requests were sent, want none", got)
			}
		})
	}
}

func TestListSubscriptionsSendsAnExplicitLimitAndOffset(t *testing.T) {
	t.Run("and reads the envelope", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(subsURI+"?limit=100&offset=0", fixture(t, "subscriptions-page-1.json"))

		page, err := g.client(t).ListSubscriptions(context.Background(), 100, 0)
		if err != nil {
			t.Fatalf("ListSubscriptions: %v", err)
		}

		if page.Total != 2 || !page.HasMore || len(page.Items) != 1 {
			t.Errorf("page = total %d, hasMore %v, %d items", page.Total, page.HasMore, len(page.Items))
		}
		if want := subsURI + "?limit=100&offset=0"; g.only(t).uri != want {
			t.Errorf("uri = %s, want %s", g.only(t).uri, want)
		}
	})

	t.Run("an empty page reads as one", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(subsURI+"?limit=100&offset=0", fixture(t, "subscriptions-empty.json"))

		page, err := g.client(t).ListSubscriptions(context.Background(), 100, 0)
		if err != nil {
			t.Fatalf("ListSubscriptions: %v", err)
		}

		if len(page.Items) != 0 || page.Total != 0 || page.HasMore {
			t.Errorf("page = total %d, hasMore %v, %d items", page.Total, page.HasMore, len(page.Items))
		}
		if EmptyPage[Subscription]().Items == nil {
			t.Error("EmptyPage has a nil Items slice; a caller iterating one never wants a nil")
		}
	})

	t.Run("a page size outside the documented range is refused", func(t *testing.T) {
		cases := []struct {
			name          string
			limit, offset int
		}{
			{"a limit of zero", 0, 0},
			{"a limit above a hundred", 101, 0},
			{"a negative offset", 10, -1},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				g := newGateway(t)

				_, err := g.client(t).ListSubscriptions(context.Background(), c.limit, c.offset)

				if !errors.Is(err, ErrInvalidRequest) {
					t.Errorf("error = %v, want an ErrInvalidRequest", err)
				}
				if got := len(g.requests()); got != 0 {
					t.Errorf("%d requests were sent, want none", got)
				}
			})
		}
	})
}

func TestSubscriptionReadsItsMinorUnitPriceAndItsPendingChange(t *testing.T) {
	g := newGateway(t)
	g.stubOK(subsURI+"?limit=50&offset=1", fixture(t, "subscriptions-page-2.json"))

	page, err := g.client(t).ListSubscriptions(context.Background(), 50, 1)
	if err != nil {
		t.Fatalf("ListSubscriptions: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("want one subscription, got %d", len(page.Items))
	}
	subscription := page.Items[0]

	t.Run("its own fields", func(t *testing.T) {
		if subscription.ID != "sub_bbb" {
			t.Errorf("id = %q", subscription.ID)
		}
		if subscription.CustomerEmail != "second@example.com" || subscription.CustomerName != "Second Buyer" {
			t.Errorf("customer = %q / %q", subscription.CustomerEmail, subscription.CustomerName)
		}
		if subscription.PlanName != "Pro" || subscription.LinkID != "pl_9d3" {
			t.Errorf("plan = %q / %q", subscription.PlanName, subscription.LinkID)
		}
		if subscription.BillingInterval != BillingYear {
			t.Errorf("billingInterval = %q", subscription.BillingInterval)
		}
		if subscription.RawStatus != "past_due" || subscription.Status() != payments.StatusPastDue {
			t.Errorf("status = %q / %q", subscription.RawStatus, subscription.Status())
		}
		// 1999 minor units, not 1999 euro.
		wantMoney(t, subscription.Amount, "19.99", "EUR")
		wantTime(t, subscription.CurrentPeriodEnd, "2026-09-01T00:00:00Z")
		if subscription.StripeSubscriptionID != "sub_stripe_bbb" {
			t.Errorf("stripeSubscriptionId = %q", subscription.StripeSubscriptionID)
		}
		if !subscription.CancelAtPeriodEnd {
			t.Error("cancelAtPeriodEnd = false, want true")
		}
		wantTime(t, subscription.CanceledAt, "2026-08-20T10:00:00Z")
		wantTime(t, subscription.EffectiveCancelDate, "2026-09-01T00:00:00Z")
		if plan := subscription.Plan(); plan == nil || plan.Ref != "pl_9d3" {
			t.Errorf("Plan() = %+v", plan)
		}
	})

	t.Run("its pending plan change", func(t *testing.T) {
		pending := subscription.PendingPlanChange
		if pending == nil {
			t.Fatal("want a pending plan change")
		}
		if pending.LinkID != "pl_starter" || pending.PlanName != "Starter" {
			t.Errorf("pending = %q / %q", pending.LinkID, pending.PlanName)
		}
		wantMoney(t, pending.Amount, "9.99", "EUR")
		wantTime(t, pending.EffectiveAt, "2026-09-01T00:00:00Z")
		if plan := pending.AsPlan(); plan == nil || plan.DisplayName() != "Starter" {
			t.Errorf("AsPlan() = %+v", plan)
		}
	})
}

func TestCancelSubscriptionSendsTheFlagExplicitlyEitherWay(t *testing.T) {
	tests := []struct {
		name        string
		atPeriodEnd bool
		want        string
	}{
		{"deferred to the end of the paid period", true, `{"atPeriodEnd":true}`},
		// The SDK defaults an absent flag to true. A default that decides whether somebody keeps the
		// access they paid for is not one to inherit silently.
		{"immediate, sent as false rather than omitted", false, `{"atPeriodEnd":false}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)
			g.stubOK(subsURI+"/sub_bbb/cancel", fixture(t, "subscription-cancel.json"))

			result, err := g.client(t).CancelSubscription(context.Background(), "sub_bbb", test.atPeriodEnd)
			if err != nil {
				t.Fatalf("CancelSubscription: %v", err)
			}

			if result.RawStatus != "active" || result.Status() != payments.StatusActive {
				t.Errorf("status = %q / %q", result.RawStatus, result.Status())
			}
			if !result.CancelAtPeriodEnd {
				t.Error("cancelAtPeriodEnd = false, want what the gateway said")
			}
			wantTime(t, result.CurrentPeriodEnd, "2026-10-01T00:00:00Z")
			wantTime(t, result.EffectiveCancelDate, "2026-10-01T00:00:00Z")

			request := g.only(t)
			if request.method != http.MethodPost {
				t.Errorf("method = %s, want POST", request.method)
			}
			if request.body != test.want {
				t.Errorf("body = %s, want %s", request.body, test.want)
			}
			if got := request.header.Get("content-type"); got != jsonContentType {
				t.Errorf("content-type = %q, want %q", got, jsonContentType)
			}
		})
	}
}

func TestListCustomersIsReadOnlyAndListOnly(t *testing.T) {
	const uri = "/api/v1/gateway/customers?limit=20&offset=0"
	g := newGateway(t)
	g.stubOK(uri, fixture(t, "customers.json"))

	page, err := g.client(t).ListCustomers(context.Background(), 20, 0)
	if err != nil {
		t.Fatalf("ListCustomers: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("want one customer, got %d", len(page.Items))
	}
	customer := page.Items[0]

	t.Run("as AgentaOS states it", func(t *testing.T) {
		if customer.ID != "cus_31" || customer.Email != "buyer@example.com" {
			t.Errorf("customer = %q / %q", customer.ID, customer.Email)
		}
		if customer.Name != "A Buyer" || customer.Country != "MK" {
			t.Errorf("name/country = %q / %q", customer.Name, customer.Country)
		}
		if customer.VATNumber != "MK4030000000000" || customer.StripeCustomerID != "cus_stripe_31" {
			t.Errorf("vat/stripe = %q / %q", customer.VATNumber, customer.StripeCustomerID)
		}
		wantTime(t, customer.CreatedAt, "2026-07-15T08:30:00Z")
		if g.only(t).method != http.MethodGet {
			t.Errorf("method = %s, want GET", g.only(t).method)
		}
	})

	t.Run("in the SPI's own vocabulary", func(t *testing.T) {
		spi := customer.ToSPI()
		if spi.Reference != "cus_31" || spi.Email != "buyer@example.com" {
			t.Errorf("spi = %+v", spi)
		}
		if spi.CountryCode != "MK" || spi.VATNumber != "MK4030000000000" {
			t.Errorf("spi = %+v", spi)
		}
	})
}
