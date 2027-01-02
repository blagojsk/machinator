package agentaos

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// observedAt is the moment the stub gateway "answered", pinned so two snapshots are comparable.
var observedAt = time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)

// providerOver is a provider over this gateway, with no webhook secret and a pinned clock.
func providerOver(t *testing.T, g *gateway, config Config) *Provider {
	t.Helper()
	provider, err := NewProviderWith(clientFor(t, config), nil, func() time.Time { return observedAt })
	if err != nil {
		t.Fatalf("NewProviderWith: %v", err)
	}
	return provider
}

func TestProviderDeclaresWhatItCanDoAndOmitsWhatItCannot(t *testing.T) {
	g := newGateway(t)
	provider := providerOver(t, g, g.config(t))

	if provider.ID() != "agentaos" {
		t.Errorf("ID() = %q", provider.ID())
	}
	declared := []payments.Capability{
		payments.CapabilityHostedCheckout,
		payments.CapabilityRecurringCheckout,
		payments.CapabilityMachinePaymentURL,
		payments.CapabilityWebhookSignature,
		payments.CapabilitySubscriptions,
		payments.CapabilityCancelAtPeriodEnd,
		payments.CapabilityReconcile,
		payments.CapabilityPlanChange,
	}
	for _, capability := range declared {
		t.Run(string(capability), func(t *testing.T) {
			if !payments.Supports(provider, capability) {
				t.Errorf("%s is not declared", capability)
			}
		})
	}
	if got := len(provider.Capabilities()); got != len(declared) {
		t.Errorf("%d capabilities declared, want %d", got, len(declared))
	}

	t.Run("and nothing it cannot", func(t *testing.T) {
		// No refund, reverse or reversal exists anywhere in the SDK; no instrument is stored or reused.
		for _, capability := range []payments.Capability{
			payments.CapabilityRefund, payments.CapabilityTokenization,
		} {
			if payments.Supports(provider, capability) {
				t.Errorf("%s is declared and must not be", capability)
			}
		}
	})

	t.Run("the catalogue is a copy", func(t *testing.T) {
		mine := provider.Capabilities()
		slices.Sort(mine)
		mine[0] = "SOMETHING_ELSE"

		if !payments.Supports(provider, payments.CapabilityHostedCheckout) {
			t.Error("a caller editing the answer reached the adapter's own set")
		}
	})

	if provider.Client() == nil {
		t.Error("Client() is nil; the calls this SPI has no vocabulary for are unreachable")
	}
}

func TestRefundRefusesByNameRatherThanInventingAnEndpoint(t *testing.T) {
	g := newGateway(t)

	_, err := providerOver(t, g, g.config(t)).Refund(
		context.Background(), payments.FullRefund("chk_1"))

	var refusal *payments.UnsupportedCapabilityError
	if !errors.As(err, &refusal) {
		t.Fatalf("want an *payments.UnsupportedCapabilityError, got %T: %v", err, err)
	}
	if refusal.Capability != payments.CapabilityRefund {
		t.Errorf("capability = %q, want REFUND", refusal.Capability)
	}
	if refusal.ProviderID() != "agentaos" {
		t.Errorf("provider = %q", refusal.ProviderID())
	}
	if got := len(g.requests()); got != 0 {
		t.Errorf("%d requests were sent; there is no endpoint to call", got)
	}
}

func TestStartCheckoutTurnsAnIntentIntoASession(t *testing.T) {
	t.Run("a one-off intent becomes a link-less session carrying its own amount", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))
		amount := payments.MustMoney("29.99", "EUR")
		customer := payments.Customer{
			Email:       "buyer@example.com",
			Name:        "A Buyer",
			CountryCode: "MK",
			VATNumber:   "MK4030000000000",
		}

		target, err := providerOver(t, g, g.config(t)).StartCheckout(context.Background(),
			payments.PaymentIntent{
				MerchantReference: "order-4471",
				Amount:            &amount,
				Description:       "A thing",
				SuccessURL:        "https://shop.example/thanks",
				CancelURL:         "https://shop.example/cart",
				ErrorURL:          "https://shop.example/oops",
				CallbackURL:       "https://shop.example/hooks/agentaos",
				Customer:          &customer,
				Metadata:          map[string]string{"campaign": "spring"},
			})
		if err != nil {
			t.Fatalf("StartCheckout: %v", err)
		}

		if target.RedirectURL != "https://pay.agentaos.ai/c/cs_live_9Kq2m4" {
			t.Errorf("redirectUrl = %q", target.RedirectURL)
		}
		if target.CheckoutRef != "cs_live_9Kq2m4" {
			t.Errorf("checkoutRef = %q", target.CheckoutRef)
		}
		if target.IFrame {
			t.Error("iframe = true; AgentaOS's page is navigated to, not embedded")
		}
		if url, present := target.MachinePayment(); !present ||
			url != "https://api.agentaos.ai/x402/cs_live_9Kq2m4" {
			t.Errorf("MachinePayment() = %q, %v", url, present)
		}

		request := g.only(t)
		for _, want := range []string{
			`"amount":29.99`, `"currency":"EUR"`,
			`"buyerEmail":"buyer@example.com"`, `"buyerVat":"MK4030000000000"`,
			`"successUrl":"https://shop.example/thanks"`,
			`"webhookUrl":"https://shop.example/hooks/agentaos"`,
			`"merchantReference":"order-4471"`, `"campaign":"spring"`,
		} {
			if !strings.Contains(request.body, want) {
				t.Errorf("body %s does not contain %s", request.body, want)
			}
		}
		// AgentaOS has two return URLs, not three; errorUrl has nowhere to go.
		for _, unwanted := range []string{"oops", "linkId"} {
			if strings.Contains(request.body, unwanted) {
				t.Errorf("body %s contains %q and must not", request.body, unwanted)
			}
		}
		// A retried checkout must resolve to the session the first attempt created.
		if got := request.header.Get("idempotency-key"); got != "order-4471" {
			t.Errorf("idempotency-key = %q, want the merchant reference", got)
		}
	})

	t.Run("a recurring intent opens a session against its subscription link", func(t *testing.T) {
		monthly := payments.Monthly()
		yearly := payments.Yearly()
		for _, test := range []struct {
			name       string
			recurrence *payments.Recurrence
		}{
			{"monthly", &monthly},
			{"yearly", &yearly},
			{"no cadence at all, which the link carries", nil},
		} {
			t.Run(test.name, func(t *testing.T) {
				g := newGateway(t)
				g.stubOK(sessionsURI, fixture(t, "checkout-created.json"))

				target, err := providerOver(t, g, g.config(t)).StartCheckout(context.Background(),
					payments.PaymentIntent{
						MerchantReference: "order-9",
						PlanRef:           "pl_9d3",
						Recurrence:        test.recurrence,
					})
				if err != nil {
					t.Fatalf("StartCheckout: %v", err)
				}
				if target.CheckoutRef != "cs_live_9Kq2m4" {
					t.Errorf("checkoutRef = %q", target.CheckoutRef)
				}

				body := g.only(t).body
				if !strings.Contains(body, `"linkId":"pl_9d3"`) {
					t.Errorf("body %s does not open a session against the link", body)
				}
				if strings.Contains(body, `"amount"`) {
					t.Errorf("body %s states a price the link already carries", body)
				}
			})
		}
	})
}

func TestStartCheckoutRefusesWhatAgentaOsCannotSell(t *testing.T) {
	quarterly := payments.Every(3, payments.PeriodMonth)
	monthly := payments.Monthly()
	amount := payments.MustMoney("19.99", "EUR")

	tests := []struct {
		name     string
		intent   payments.PaymentIntent
		code     string
		contains []string
	}{
		{
			name: "a recurrence with no plan reference",
			intent: payments.PaymentIntent{
				MerchantReference: "order-9", Amount: &amount, Recurrence: &monthly,
			},
			code:     "recurrence_without_plan",
			contains: []string{`payment link of type "subscription"`, "planRef"},
		},
		{
			name: "a cadence AgentaOS cannot bill",
			intent: payments.PaymentIntent{
				MerchantReference: "order-9", PlanRef: "pl_9d3", Recurrence: &quarterly,
			},
			code:     "unsupported_recurrence",
			contains: []string{"monthly or yearly", "3 MONTH"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)

			_, err := providerOver(t, g, g.config(t)).StartCheckout(context.Background(), test.intent)

			failure := providerError(t, err)
			if failure.Code != test.code {
				t.Errorf("code = %q, want %q", failure.Code, test.code)
			}
			for _, want := range test.contains {
				if !strings.Contains(failure.Error(), want) {
					t.Errorf("message %q does not contain %q", failure.Error(), want)
				}
			}
			if failure.OutcomeUnknown() {
				t.Error("outcomeUnknown = true; nothing was sent")
			}
			if got := len(g.requests()); got != 0 {
				t.Errorf("%d requests were sent, want none", got)
			}
		})
	}

	t.Run("an intent with neither an amount nor a plan", func(t *testing.T) {
		g := newGateway(t)

		_, err := providerOver(t, g, g.config(t)).StartCheckout(
			context.Background(), payments.PaymentIntent{MerchantReference: "order-9"})

		if !errors.Is(err, payments.ErrInvalidIntent) {
			t.Errorf("error = %v, want an ErrInvalidIntent", err)
		}
		if got := len(g.requests()); got != 0 {
			t.Errorf("%d requests were sent, want none", got)
		}
	})

	t.Run("a session with nowhere to send the buyer", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(sessionsURI, `{"session_id":"cs_1","checkout_url":null}`)
		amount := payments.MustMoney("1.00", "EUR")

		_, err := providerOver(t, g, g.config(t)).StartCheckout(context.Background(),
			payments.PaymentIntent{MerchantReference: "order-9", Amount: &amount})

		failure := providerError(t, err)
		if failure.Code != "malformed_response" {
			t.Errorf("code = %q, want malformed_response", failure.Code)
		}
		if !strings.Contains(failure.Error(), "cs_1") {
			t.Errorf("message %q does not name the session it opened", failure.Error())
		}
	})
}

func TestReconcilePagesTheListBecauseThereIsNoRetrieve(t *testing.T) {
	t.Run("finding it on the second page", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(subsURI+"?limit=1&offset=0", fixture(t, "subscriptions-page-1.json"))
		g.stubOK(subsURI+"?limit=1&offset=1", fixture(t, "subscriptions-page-2.json"))

		snapshot, err := providerOver(t, g, g.config(t).WithPageSize(1)).Reconcile(
			context.Background(), "sub_bbb")
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}

		if snapshot.SubscriptionRef != "sub_bbb" {
			t.Errorf("subscriptionRef = %q", snapshot.SubscriptionRef)
		}
		if snapshot.Status != payments.StatusPastDue {
			t.Errorf("status = %q, want PAST_DUE", snapshot.Status)
		}
		wantMoney(t, snapshot.Amount, "19.99", "EUR")
		if snapshot.Plan == nil || snapshot.Plan.Ref != "pl_9d3" {
			t.Errorf("plan = %+v", snapshot.Plan)
		}
		wantTime(t, snapshot.CurrentPeriodEnd, "2026-09-01T00:00:00Z")
		if until, known := snapshot.ActiveUntil(); !known {
			t.Error("ActiveUntil() says nothing, and a licence gate has nothing to write down")
		} else {
			wantTime(t, until, "2026-09-01T00:00:00Z")
		}
		if !snapshot.CancelAtPeriodEnd {
			t.Error("cancelAtPeriodEnd = false")
		}
		wantTime(t, snapshot.EffectiveCancelDate, "2026-09-01T00:00:00Z")
		if snapshot.CustomerRef != "second@example.com" {
			t.Errorf("customerRef = %q", snapshot.CustomerRef)
		}
		// Set by the adapter when the gateway answered, so two snapshots are comparable.
		if !snapshot.ObservedAt.Equal(observedAt) {
			t.Errorf("observedAt = %s, want %s", snapshot.ObservedAt, observedAt)
		}
		if got := len(g.requests()); got != 2 {
			t.Errorf("%d requests, want two", got)
		}
	})

	t.Run("stopping at the first page when it is there", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(subsURI+"?limit=1&offset=0", fixture(t, "subscriptions-page-1.json"))

		snapshot, err := providerOver(t, g, g.config(t).WithPageSize(1)).Reconcile(
			context.Background(), "sub_aaa")
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}

		if snapshot.Status != payments.StatusActive {
			t.Errorf("status = %q, want ACTIVE", snapshot.Status)
		}
		if got := len(g.requests()); got != 1 {
			t.Errorf("%d requests, want one", got)
		}
	})

	t.Run("saying not found rather than returning nothing", func(t *testing.T) {
		g := newGateway(t)
		g.stubOK(subsURI+"?limit=100&offset=0", fixture(t, "subscriptions-empty.json"))

		_, err := providerOver(t, g, g.config(t)).Reconcile(context.Background(), "sub_zzz")

		failure := providerError(t, err)
		if failure.Code != "not_found" {
			t.Errorf("code = %q, want not_found", failure.Code)
		}
		if !strings.Contains(failure.Error(), "sub_zzz") {
			t.Errorf("message %q does not name what it looked for", failure.Error())
		}
	})

	t.Run("giving up rather than paging forever on a stuck has_more", func(t *testing.T) {
		g := newGateway(t)
		g.stubPath(subsURI, 200, fixture(t, "subscriptions-page-1.json"))

		_, err := providerOver(t, g, g.config(t).WithPageSize(1)).Reconcile(
			context.Background(), "sub_zzz")

		failure := providerError(t, err)
		if failure.Code != "reconcile_exhausted" {
			t.Errorf("code = %q, want reconcile_exhausted", failure.Code)
		}
		if got := len(g.requests()); got != maxReconcilePages {
			t.Errorf("%d requests, want %d", got, maxReconcilePages)
		}
	})
}

func TestCancelSubscriptionAnswersWithTheDateAccessIsOwedUntil(t *testing.T) {
	g := newGateway(t)
	g.stubOK(subsURI+"/sub_bbb/cancel", fixture(t, "subscription-cancel.json"))

	snapshot, err := providerOver(t, g, g.config(t)).CancelSubscription(
		context.Background(), "sub_bbb", true)
	if err != nil {
		t.Fatalf("CancelSubscription: %v", err)
	}

	if snapshot.SubscriptionRef != "sub_bbb" {
		t.Errorf("subscriptionRef = %q", snapshot.SubscriptionRef)
	}
	if snapshot.Status != payments.StatusActive {
		t.Errorf("status = %q, want what the gateway said", snapshot.Status)
	}
	if !snapshot.CancelAtPeriodEnd {
		t.Error("cancelAtPeriodEnd = false")
	}
	wantTime(t, snapshot.EffectiveCancelDate, "2026-10-01T00:00:00Z")
	if !snapshot.ObservedAt.Equal(observedAt) {
		t.Errorf("observedAt = %s", snapshot.ObservedAt)
	}
	// The cancel response states neither, and inventing them from a second request would report a plan
	// that may have changed since.
	if snapshot.Plan != nil || snapshot.Amount != nil {
		t.Errorf("plan = %+v, amount = %+v; both must be absent", snapshot.Plan, snapshot.Amount)
	}
}

func TestProviderRefusesABlankReferenceBeforeCallingAnything(t *testing.T) {
	tests := []struct {
		name string
		call func(*Provider) error
	}{
		{"reconcile", func(p *Provider) error {
			_, err := p.Reconcile(context.Background(), " ")
			return err
		}},
		{"cancel a subscription", func(p *Provider) error {
			_, err := p.CancelSubscription(context.Background(), "", true)
			return err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)

			err := test.call(providerOver(t, g, g.config(t)))

			if !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("error = %v, want an ErrInvalidRequest", err)
			}
			if got := len(g.requests()); got != 0 {
				t.Errorf("%d requests were sent, want none", got)
			}
		})
	}
}

func TestNewProviderRefusesWhatItCannotBeBuiltFrom(t *testing.T) {
	t.Run("no client", func(t *testing.T) {
		if _, err := NewProviderWith(nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("error = %v, want an ErrInvalidConfig", err)
		}
	})

	t.Run("an unusable configuration", func(t *testing.T) {
		if _, err := NewProvider(Config{}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("error = %v, want an ErrInvalidConfig", err)
		}
	})

	t.Run("no clock, which means the system one", func(t *testing.T) {
		g := newGateway(t)

		provider, err := NewProviderWith(g.client(t), nil, nil)
		if err != nil {
			t.Fatalf("NewProviderWith: %v", err)
		}
		if provider.now == nil {
			t.Error("now is nil; every snapshot would carry the zero time")
		}
	})

	t.Run("a configuration with a secret builds a verifier", func(t *testing.T) {
		config, err := NewConfig(testAPIKey)
		if err != nil {
			t.Fatalf("NewConfig: %v", err)
		}
		provider, err := NewProvider(config.WithWebhookSecret(testSecret))
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		if provider.verifier == nil {
			t.Error("no verifier was built, so every webhook would be refused")
		}
	})
}
