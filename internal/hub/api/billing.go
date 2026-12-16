package api

import (
	"io"
	"net/http"
)

// The hosted mode's one endpoint. table appends its row only when the hub
// was started hosted, so this is the one route under /api/ that a
// self-hosted hub's mux never registers at all. It carries no bearer token
// either: the caller is the payment provider, which authenticates by signing
// the body, so it sits outside the allowlist the way /api/agent/* does — see
// the mux in internal/cli.

// billingWebhook handles POST /api/billing/webhook/{provider}.
//
// The whole body is read before anything else, because the signature is over
// the bytes exactly as they arrived: a decoded and re-encoded body would
// verify against nothing.
//
// Every verified delivery is answered 200 — including one for a subscription
// no organization holds, which the service logs. A provider that gets
// anything else redelivers, and redelivering something this hub will never
// understand only fills a log.
func (a *api) billingWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	if err := a.svc.HandleBillingWebhook(
		r.Context(), r.PathValue("provider"), body, r.URL.RequestURI(), headerMap(r)); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// headerMap flattens the request's headers for the payment SPI, which takes
// one value per name because that is what a signature header is. A header
// sent twice keeps its first value, the same one r.Header.Get answers with.
func headerMap(r *http.Request) map[string]string {
	out := make(map[string]string, len(r.Header))
	for name, values := range r.Header {
		if len(values) > 0 {
			out[name] = values[0]
		}
	}
	return out
}
