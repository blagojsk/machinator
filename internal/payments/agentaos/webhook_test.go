package agentaos

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// signedAt is the moment every webhook in this file was signed at, and therefore every event's
// OccurredAt: AgentaOS states no other time about a delivery.
var signedAtInstant = time.Unix(testTimestamp, 0).UTC()

// mappingProvider is a provider that can verify but cannot reach anything: the base URL points at a
// closed port, so a test that accidentally called the gateway would fail rather than hang.
func mappingProvider(t *testing.T) *Provider {
	t.Helper()
	config, err := NewConfigAt("http://127.0.0.1:1", testAPIKey)
	if err != nil {
		t.Fatalf("NewConfigAt: %v", err)
	}
	verifier, err := NewWebhookVerifierWithClock(testSecret, 300*time.Second, fixedClock(testTimestamp+1))
	if err != nil {
		t.Fatalf("NewWebhookVerifierWithClock: %v", err)
	}
	provider, err := NewProviderWith(clientFor(t, config), verifier, fixedClock(testTimestamp+1))
	if err != nil {
		t.Fatalf("NewProviderWith: %v", err)
	}
	return provider
}

// handleBody signs body the way AgentaOS would and hands it to the provider.
func handleBody(t *testing.T, body string) payments.Event {
	t.Helper()
	signature := hmacHex(testSecret, strconv.FormatInt(testTimestamp, 10)+"."+body)
	event, err := mappingProvider(t).HandleWebhook(
		context.Background(), signedWebhook(signatureHeader(testTimestamp, signature), body))
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	return event
}

func handleFixture(t *testing.T, name string) payments.Event {
	t.Helper()
	return handleBody(t, fixture(t, name))
}

// wantMoney asserts an optional amount is exactly this one, digits and scale included.
func wantMoney(t *testing.T, got *payments.Money, amount, currency string) {
	t.Helper()
	if got == nil {
		t.Fatalf("want %s %s, got no amount", amount, currency)
	}
	if got.Amount != amount || got.Currency != currency {
		t.Errorf("amount = %s %s, want %s %s", got.Amount, got.Currency, amount, currency)
	}
}

func wantTime(t *testing.T, got time.Time, want string) {
	t.Helper()
	expected, err := time.Parse(time.RFC3339, want)
	if err != nil {
		t.Fatalf("bad expectation %q: %v", want, err)
	}
	if !got.Equal(expected) {
		t.Errorf("time = %s, want %s", got.Format(time.RFC3339), want)
	}
}

// eventOf asserts the event is of the wanted concrete type and hands it back.
func eventOf[T payments.Event](t *testing.T, event payments.Event) T {
	t.Helper()
	typed, ok := event.(T)
	if !ok {
		t.Fatalf("event is a %T, want a %T", event, *new(T))
	}
	return typed
}

func TestHandleWebhookMapsACompletedCheckout(t *testing.T) {
	event := eventOf[payments.CheckoutCompleted](t, handleFixture(t, "webhook-checkout-completed.json"))

	if event.CheckoutRef != "cs_live_9Kq2m4" {
		t.Errorf("checkoutRef = %q", event.CheckoutRef)
	}
	if event.MerchantReference != "order-4471" {
		t.Errorf("merchantReference = %q", event.MerchantReference)
	}
	// The webhook sends "29.99" as a string where the REST resources send a decimal number.
	wantMoney(t, event.Amount, "29.99", "EUR")
	if event.PaymentRef != "0xabc123" {
		t.Errorf("paymentRef = %q", event.PaymentRef)
	}
	if event.Metadata["campaign"] != "spring" {
		t.Errorf("metadata = %v", event.Metadata)
	}
	// The merchant reference stays in the metadata as well: that map is what the provider returned.
	if event.Metadata[MerchantReferenceKey] != "order-4471" {
		t.Errorf("metadata lost the merchant reference: %v", event.Metadata)
	}
	if !event.OccurredAt.Equal(signedAtInstant) {
		t.Errorf("occurredAt = %s, want %s", event.OccurredAt, signedAtInstant)
	}
	if event.Acknowledgement != "" {
		t.Errorf("acknowledgement = %q, want it empty", event.Acknowledgement)
	}
	if event.Header().Provider != ProviderID {
		t.Errorf("provider = %q", event.Header().Provider)
	}
	if !strings.Contains(event.RawPayload, "checkout.session.completed") {
		t.Error("the raw payload did not travel with the event")
	}
}

func TestHandleWebhookMapsASubscriptionLifecycle(t *testing.T) {
	t.Run("created, in the camelCase types.ts names", func(t *testing.T) {
		event := eventOf[payments.SubscriptionCreated](t, handleFixture(t, "webhook-subscription-created.json"))

		if event.SubscriptionRef != "sub_bbb" {
			t.Errorf("subscriptionRef = %q", event.SubscriptionRef)
		}
		if event.Status != payments.StatusTrialing {
			t.Errorf("status = %q, want TRIALING", event.Status)
		}
		if event.Plan == nil || event.Plan.Ref != "pl_9d3" || event.Plan.DisplayName() != "Pro" {
			t.Errorf("plan = %+v", event.Plan)
		}
		wantMoney(t, event.Amount, "19.99", "EUR")
		wantTime(t, event.CurrentPeriodEnd, "2026-10-01T00:00:00Z")
		if event.CustomerRef != "second@example.com" {
			t.Errorf("customerRef = %q", event.CustomerRef)
		}
		// No trial end is reported; currentPeriodEnd is very probably it, and "very probably" is not
		// what a licence gate should be told.
		if !event.TrialEndsAt.IsZero() {
			t.Errorf("trialEndsAt = %s, want it unset", event.TrialEndsAt)
		}
	})

	t.Run("created, written in snake_case instead", func(t *testing.T) {
		// types.ts names the payload's fields in camelCase and the REST layer's snakeToCamel never runs
		// on a webhook body. Reading both spellings is how this survives being wrong about which.
		event := eventOf[payments.SubscriptionCreated](
			t, handleFixture(t, "webhook-subscription-created-snake.json"))

		if event.SubscriptionRef != "sub_snake" {
			t.Errorf("subscriptionRef = %q", event.SubscriptionRef)
		}
		if event.Plan == nil || event.Plan.DisplayName() != "Pro" {
			t.Errorf("plan = %+v", event.Plan)
		}
		wantMoney(t, event.Amount, "19.99", "EUR")
		wantTime(t, event.CurrentPeriodEnd, "2026-10-01T00:00:00Z")
		if event.CustomerRef != "snake@example.com" {
			t.Errorf("customerRef = %q", event.CustomerRef)
		}
	})

	t.Run("renewed carries the new expiry", func(t *testing.T) {
		event := eventOf[payments.SubscriptionRenewed](t, handleFixture(t, "webhook-subscription-renewed.json"))

		if event.SubscriptionRef != "sub_bbb" {
			t.Errorf("subscriptionRef = %q", event.SubscriptionRef)
		}
		if event.Status != payments.StatusActive {
			t.Errorf("status = %q, want ACTIVE", event.Status)
		}
		wantTime(t, event.CurrentPeriodEnd, "2026-11-01T00:00:00Z")
		wantMoney(t, event.Amount, "19.99", "EUR")
		if event.Plan == nil || event.Plan.Ref != "pl_9d3" {
			t.Errorf("plan = %+v", event.Plan)
		}
	})
}

func TestHandleWebhookSeparatesOneFailedRenewalFromTheEndOfDunning(t *testing.T) {
	t.Run("past_due is one attempt of several", func(t *testing.T) {
		event := eventOf[payments.PaymentFailed](
			t, handleFixture(t, "webhook-subscription-payment-failed.json"))

		if event.SubscriptionRef != "sub_bbb" {
			t.Errorf("subscriptionRef = %q", event.SubscriptionRef)
		}
		if event.SubscriptionStatus != payments.StatusPastDue {
			t.Errorf("subscriptionStatus = %q, want PAST_DUE", event.SubscriptionStatus)
		}
		if ref, ok := event.Subscription(); !ok || ref != "sub_bbb" {
			t.Errorf("Subscription() = %q, %v", ref, ok)
		}
		wantMoney(t, event.Amount, "19.99", "EUR")
	})

	t.Run("unpaid is the end of the road", func(t *testing.T) {
		// "unpaid" is Stripe's end of dunning. Sending a PaymentFailed here would leave a consumer
		// waiting for a further event that is never coming.
		event := eventOf[payments.DunningExhausted](
			t, handleFixture(t, "webhook-subscription-payment-failed-unpaid.json"))

		if event.SubscriptionRef != "sub_bbb" {
			t.Errorf("subscriptionRef = %q", event.SubscriptionRef)
		}
		if event.Status != payments.StatusExpired {
			t.Errorf("status = %q, want EXPIRED", event.Status)
		}
		wantMoney(t, event.Amount, "19.99", "EUR")
	})
}

func TestHandleWebhookReadsACancellationsTimingAndItsDate(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		wantTiming   payments.EffectiveTiming
		wantStatus   payments.SubscriptionStatus
		wantEffect   string
		fromSigned   bool
		endsAtPeriod bool
	}{
		{
			name:         "deferred, with the period end to honour",
			body:         fixtureName("webhook-subscription-canceled.json"),
			wantTiming:   payments.TimingAtPeriodEnd,
			wantStatus:   payments.StatusActive,
			wantEffect:   "2026-10-01T00:00:00Z",
			endsAtPeriod: true,
		},
		{
			name:       "immediate, ending at the moment it was signed",
			body:       fixtureName("webhook-subscription-canceled-immediate.json"),
			wantTiming: payments.TimingImmediate,
			wantStatus: payments.StatusCancelled,
			fromSigned: true,
		},
		{
			name:         "deferred with no dates at all falls back to the signature",
			body:         `{"type":"subscription.canceled","data":{"id":"s","cancelAtPeriodEnd":true}}`,
			wantTiming:   payments.TimingAtPeriodEnd,
			wantStatus:   payments.StatusUnknown,
			fromSigned:   true,
			endsAtPeriod: true,
		},
		{
			name: "an effectiveCancelDate wins over the period end",
			body: `{"type":"subscription.canceled","data":{"id":"s","cancelAtPeriodEnd":true,` +
				`"effectiveCancelDate":"2027-01-01T00:00:00Z","currentPeriodEnd":"2026-10-01T00:00:00Z"}}`,
			wantTiming:   payments.TimingAtPeriodEnd,
			wantStatus:   payments.StatusUnknown,
			wantEffect:   "2027-01-01T00:00:00Z",
			endsAtPeriod: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := test.body
			if strings.HasSuffix(body, ".json") {
				body = fixture(t, body)
			}
			event := eventOf[payments.SubscriptionCancelled](t, handleBody(t, body))

			if event.Timing != test.wantTiming {
				t.Errorf("timing = %q, want %q", event.Timing, test.wantTiming)
			}
			if event.EndsAtPeriodEnd() != test.endsAtPeriod {
				t.Errorf("EndsAtPeriodEnd = %v, want %v", event.EndsAtPeriodEnd(), test.endsAtPeriod)
			}
			if event.Status != test.wantStatus {
				t.Errorf("status = %q, want %q", event.Status, test.wantStatus)
			}
			if test.fromSigned {
				if !event.EffectiveAt.Equal(signedAtInstant) {
					t.Errorf("effectiveAt = %s, want the signature's %s", event.EffectiveAt, signedAtInstant)
				}
				return
			}
			wantTime(t, event.EffectiveAt, test.wantEffect)
		})
	}
}

func TestHandleWebhookNamesAPlanChangeOnlyWhenThePayloadDoes(t *testing.T) {
	t.Run("a pending plan is a plan change at period end", func(t *testing.T) {
		event := eventOf[payments.SubscriptionPlanChanged](
			t, handleFixture(t, "webhook-subscription-updated.json"))

		if event.PreviousPlan.Ref != "pl_9d3" || event.PreviousPlan.DisplayName() != "Pro" {
			t.Errorf("previousPlan = %+v", event.PreviousPlan)
		}
		if event.NewPlan.Ref != "pl_starter" || event.NewPlan.DisplayName() != "Starter" {
			t.Errorf("newPlan = %+v", event.NewPlan)
		}
		if event.Timing != payments.TimingAtPeriodEnd {
			t.Errorf("timing = %q, want AT_PERIOD_END", event.Timing)
		}
		wantTime(t, event.EffectiveAt, "2026-10-01T00:00:00Z")
	})

	t.Run("no effective date falls back to the period end, then to the signature", func(t *testing.T) {
		onPeriodEnd := eventOf[payments.SubscriptionPlanChanged](t, handleBody(t,
			`{"type":"subscription.updated","data":{"id":"s","linkId":"a",`+
				`"currentPeriodEnd":"2026-12-01T00:00:00Z","pendingPlan":{"linkId":"b"}}}`))
		onSignature := eventOf[payments.SubscriptionPlanChanged](t, handleBody(t,
			`{"type":"subscription.updated","data":{"id":"s","linkId":"a","pendingPlan":{"linkId":"b"}}}`))

		wantTime(t, onPeriodEnd.EffectiveAt, "2026-12-01T00:00:00Z")
		if !onSignature.EffectiveAt.Equal(signedAtInstant) {
			t.Errorf("effectiveAt = %s, want the signature's %s", onSignature.EffectiveAt, signedAtInstant)
		}
	})
}

func TestHandleWebhookKeepsWhatItCannotHonestlyName(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantType string
		contains string
	}{
		{
			// send.* is money leaving the merchant's own wallet. Mapping it to PaymentSucceeded would
			// record an inbound payment for money that went the other way.
			name:     "a wallet send is not a payment to this merchant",
			body:     fixtureName("webhook-send-completed.json"),
			wantType: "send.completed",
		},
		{
			// The event says only that SOMETHING changed; without a pending plan it might be the payment
			// method, the quantity or a cancellation being withdrawn.
			name:     "an update with no pending plan",
			body:     fixtureName("webhook-subscription-updated-no-plan.json"),
			wantType: "subscription.updated",
			contains: "sub_bbb",
		},
		{
			name:     "an update whose new plan names no link",
			body:     `{"type":"subscription.updated","data":{"id":"s","linkId":"a","pendingPlan":{"planName":"Starter"}}}`,
			wantType: "subscription.updated",
		},
		{
			name:     "a type this adapter does not model",
			body:     `{"type":"invoice.voided","data":{}}`,
			wantType: "invoice.voided",
			contains: "invoice.voided",
		},
		{
			name:     "a verified body that is not JSON is still a fact worth keeping",
			body:     "not json at all",
			wantType: "",
			contains: "not json at all",
		},
		{
			name:     "a checkout with no session id",
			body:     `{"type":"checkout.session.completed","data":{}}`,
			wantType: "checkout.session.completed",
		},
		{
			name:     "a subscription.created with no id",
			body:     `{"type":"subscription.created","data":{}}`,
			wantType: "subscription.created",
		},
		{
			name:     "a payment failure with no id",
			body:     `{"type":"subscription.payment_failed","data":{}}`,
			wantType: "subscription.payment_failed",
		},
		{
			name:     "a cancellation with no id",
			body:     `{"type":"subscription.canceled","data":{}}`,
			wantType: "subscription.canceled",
		},
		{
			name:     "an update with an id and nothing else",
			body:     `{"type":"subscription.updated","data":{"id":"s"}}`,
			wantType: "subscription.updated",
		},
		{
			// The new expiry IS the event; substituting a computed date would write a wrong one into a
			// licence gate.
			name:     "a renewal with no new expiry",
			body:     `{"type":"subscription.renewed","data":{"id":"sub_bbb"}}`,
			wantType: "subscription.renewed",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := test.body
			if strings.HasSuffix(body, ".json") {
				body = fixture(t, body)
			}
			event := eventOf[payments.UnknownEvent](t, handleBody(t, body))

			if event.ProviderEventType != test.wantType {
				t.Errorf("providerEventType = %q, want %q", event.ProviderEventType, test.wantType)
			}
			if test.contains != "" && !strings.Contains(event.RawPayload, test.contains) {
				t.Errorf("raw payload %q does not contain %q", event.RawPayload, test.contains)
			}
		})
	}
}

func TestHandleWebhookOmitsAPriceItCannotScaleRatherThanGuessingIt(t *testing.T) {
	event := eventOf[payments.SubscriptionCreated](t, handleBody(t,
		`{"type":"subscription.created","data":{"id":"sub_jpy","status":"active","currency":"JPY",`+
			`"amountMinor":1999,"linkId":"pl_x"}}`))

	if event.Amount != nil {
		t.Errorf("amount = %v, want it omitted", event.Amount)
	}
	if event.SubscriptionRef != "sub_jpy" {
		t.Errorf("subscriptionRef = %q — the fact survived, only the price was dropped", event.SubscriptionRef)
	}
}

func TestHandleWebhookGivesTheSameDeliveryTheSameEventID(t *testing.T) {
	first := handleFixture(t, "webhook-subscription-created.json")
	second := handleFixture(t, "webhook-subscription-created.json")
	other := handleFixture(t, "webhook-subscription-renewed.json")
	send := eventOf[payments.UnknownEvent](t, handleFixture(t, "webhook-send-completed.json"))

	if first.Header().EventID != second.Header().EventID {
		t.Errorf("a redelivery got a new id: %q then %q", first.Header().EventID, second.Header().EventID)
	}
	if want := EventID("subscription.created", "sub_bbb", testTimestamp); first.Header().EventID != want {
		t.Errorf("eventId = %q, want %q", first.Header().EventID, want)
	}
	// Pinned, so a change to the derivation is a change somebody had to write down.
	if want := "agentaos_e343feaaa09aec635c43036a1e41a467"; first.Header().EventID != want {
		t.Errorf("eventId = %q, want %q", first.Header().EventID, want)
	}
	if first.Header().EventID == other.Header().EventID {
		t.Error("two different events about the same subscription share an id")
	}
	if want := EventID("send.completed", "tx_5512", testTimestamp); send.Header().EventID != want {
		t.Errorf("a send's id = %q, want it keyed on the transaction id %q", send.Header().EventID, want)
	}
}

func TestHandleWebhookRefusesBeforeItReadsAnything(t *testing.T) {
	t.Run("an unsigned request", func(t *testing.T) {
		_, err := mappingProvider(t).HandleWebhook(context.Background(), signedWebhook("", `{"type":"ping"}`))

		var refusal *payments.WebhookVerificationError
		if !errors.As(err, &refusal) {
			t.Fatalf("want a verification refusal, got %v", err)
		}
		if refusal.Reason() != "signature_header_absent" {
			t.Errorf("reason = %q", refusal.Reason())
		}
		if refusal.ProviderID() != ProviderID {
			t.Errorf("provider = %q", refusal.ProviderID())
		}
	})

	t.Run("every request, when no secret is configured", func(t *testing.T) {
		config, err := NewConfigAt("http://127.0.0.1:1", testAPIKey)
		if err != nil {
			t.Fatalf("NewConfigAt: %v", err)
		}
		provider, err := NewProvider(config)
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}

		_, err = provider.HandleWebhook(context.Background(), signedWebhook("t=1,v1=aa", "{}"))

		var refusal *payments.WebhookVerificationError
		if !errors.As(err, &refusal) {
			t.Fatalf("want a verification refusal, got %v", err)
		}
		if refusal.Reason() != "no_webhook_secret" {
			t.Errorf("reason = %q, want no_webhook_secret", refusal.Reason())
		}
	})
}

// fixtureName marks a table entry whose body is a file under testdata rather than a literal.
func fixtureName(name string) string { return name }
