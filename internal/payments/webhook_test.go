package payments

import (
	"slices"
	"strings"
	"testing"
)

func TestPostWebhook(t *testing.T) {
	body := []byte("original-body")
	w := PostWebhook(body, "/webhooks/agentaos", map[string]string{"X-Signature": "sig-value"})

	if got := w.Method(); got != "POST" {
		t.Errorf("Method() = %q, want %q", got, "POST")
	}

	// The body must be copied at construction: mutating the caller's slice afterwards must not
	// reach what the webhook reports.
	body[0] = 'X'
	if got := w.BodyAsString(); got != "original-body" {
		t.Errorf("BodyAsString() = %q, want %q after the caller's slice was mutated", got, "original-body")
	}
	if got := string(w.Body()); got != "original-body" {
		t.Errorf("Body() = %q, want %q after the caller's slice was mutated", got, "original-body")
	}
}

func TestInboundWebhook_BodyReturnsACopy(t *testing.T) {
	w := PostWebhook([]byte("payload"), "/webhooks/agentaos", nil)

	got := w.Body()
	got[0] = 'Z'

	again := w.Body()
	if string(again) != "payload" {
		t.Errorf("Body() = %q after mutating a previously returned copy, want %q", again, "payload")
	}
}

func TestNewInboundWebhook_SkipsEmptyHeaderName(t *testing.T) {
	w := NewInboundWebhook("POST", []byte("x"), "/x", map[string]string{"": "ignored", "X-Real": "value"})

	got := w.HeaderNames()
	want := []string{"x-real"}
	if !slices.Equal(got, want) {
		t.Errorf("HeaderNames() = %v, want %v", got, want)
	}
}

func TestInboundWebhook_Header(t *testing.T) {
	w := PostWebhook([]byte("x"), "/webhooks/agentaos", map[string]string{"X-AgentaOS-Signature": "sig-value"})

	tests := []struct {
		name        string
		lookup      string
		wantValue   string
		wantPresent bool
	}{
		{"as it was sent", "X-AgentaOS-Signature", "sig-value", true},
		{"all lower case", "x-agentaos-signature", "sig-value", true},
		{"all upper case", "X-AGENTAOS-SIGNATURE", "sig-value", true},
		{"absent header", "X-Missing", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, present := w.Header(tt.lookup)
			if present != tt.wantPresent {
				t.Errorf("present = %v, want %v", present, tt.wantPresent)
			}
			if got != tt.wantValue {
				t.Errorf("value = %q, want %q", got, tt.wantValue)
			}
		})
	}
}

func TestInboundWebhook_HeaderOnNilHeaders(t *testing.T) {
	w := PostWebhook([]byte("x"), "/webhooks/agentaos", nil)

	if _, present := w.Header("X-Any"); present {
		t.Error("Header() present = true for a nil headers map, want false")
	}
	if names := w.HeaderNames(); len(names) != 0 {
		t.Errorf("HeaderNames() = %v, want empty", names)
	}
}

func TestInboundWebhook_HeaderNames(t *testing.T) {
	w := PostWebhook([]byte("x"), "/webhooks/agentaos", map[string]string{
		"X-Zebra":      "1",
		"X-Alpha":      "2",
		"Content-Type": "application/json",
	})

	got := w.HeaderNames()
	want := []string{"content-type", "x-alpha", "x-zebra"}
	if !slices.Equal(got, want) {
		t.Errorf("HeaderNames() = %v, want %v", got, want)
	}
}

func TestInboundWebhook_RequestURI(t *testing.T) {
	w := PostWebhook([]byte("x"), "/webhooks/agentaos?merchant=42", nil)
	if got := w.RequestURI(); got != "/webhooks/agentaos?merchant=42" {
		t.Errorf("RequestURI() = %q, want %q", got, "/webhooks/agentaos?merchant=42")
	}
}

func TestInboundWebhook_String(t *testing.T) {
	t.Run("carries method, uri, byte count and header names", func(t *testing.T) {
		w := PostWebhook([]byte("abcde"), "/webhooks/agentaos", map[string]string{"X-Signature": "sig"})
		got := w.String()
		for _, want := range []string{"POST", "/webhooks/agentaos", "5", "x-signature"} {
			if !strings.Contains(got, want) {
				t.Errorf("String() = %q, want it to contain %q", got, want)
			}
		}
	})

	// A webhook body carries customer data and String ends up in logs — it must never render
	// the body, whatever the body contains.
	t.Run("never renders the body", func(t *testing.T) {
		w := PostWebhook([]byte("super-secret-customer-data"), "/webhooks/agentaos", nil)
		got := w.String()
		if strings.Contains(got, "super-secret-customer-data") {
			t.Errorf("String() = %q, must not contain the body", got)
		}
	})
}
