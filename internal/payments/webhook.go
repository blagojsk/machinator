package payments

import (
	"fmt"
	"net/textproto"
	"slices"
	"strings"
)

// InboundWebhook is one inbound webhook request, in the pieces an adapter needs to authenticate it.
//
// A whole request rather than a fixed list of named header fields, because the providers sign
// different things. Bankart's signature covers the method, a hash of the body, the Content-Type, the
// Date and the request URI; AgentaOS's covers a timestamp and the body, and travels in one header of
// its own. A struct with four named slots would have needed a new slot for the second provider and
// another for the third.
//
// The body must be the RAW bytes as received. Every signature scheme here covers the exact octets the
// provider transmitted, so a body that has been parsed and re-serialised — which is what a JSON body
// parser running before the handler produces — will not verify, however identical it looks. This is
// the single most common way a working integration is reported as a broken one.
//
// Build one with [NewInboundWebhook] or [PostWebhook]: both copy the body and fold the header names,
// which is what the Java record's compact constructor does and what makes [InboundWebhook.Header]
// case-insensitive.
type InboundWebhook struct {
	method     string
	body       []byte
	requestURI string
	headers    map[string]string
}

// NewInboundWebhook is one request, with its body copied and its headers folded for case-insensitive
// lookup.
//
// The body is copied because a caller reusing a read buffer between requests would otherwise have the
// bytes change underneath a signature check. The headers are folded because HTTP header names are
// case-insensitive (RFC 9110 §5.1) and every layer between the provider and the handler is free to
// re-case them: a plain map lookup would then miss a header that is present, and the failure would
// read as a missing signature — which is indistinguishable from an attack, and would be handled as
// one.
func NewInboundWebhook(method string, body []byte, requestURI string, headers map[string]string) InboundWebhook {
	folded := make(map[string]string, len(headers))
	for name, value := range headers {
		if name == "" {
			continue
		}
		folded[textproto.CanonicalMIMEHeaderKey(name)] = value
	}
	return InboundWebhook{
		method:     method,
		body:       slices.Clone(body),
		requestURI: requestURI,
		headers:    folded,
	}
}

// PostWebhook is a POST webhook, which is what every provider modelled here sends.
func PostWebhook(body []byte, requestURI string, headers map[string]string) InboundWebhook {
	return NewInboundWebhook("POST", body, requestURI, headers)
}

// Method is the HTTP method, e.g. POST.
func (w InboundWebhook) Method() string { return w.method }

// RequestURI is the path, plus the query string if the callback URL registered one — a callbackUrl
// may carry query parameters, and Bankart signs what it sent.
func (w InboundWebhook) RequestURI() string { return w.requestURI }

// Body is the raw request body, copied, so a caller cannot edit what was verified.
func (w InboundWebhook) Body() []byte { return slices.Clone(w.body) }

// BodyAsString is the body decoded as UTF-8, for a scheme that signs text rather than octets.
func (w InboundWebhook) BodyAsString() string { return string(w.body) }

// Header is one header by name, case-insensitively, and whether it was present.
func (w InboundWebhook) Header(name string) (string, bool) {
	value, present := w.headers[textproto.CanonicalMIMEHeaderKey(name)]
	return value, present
}

// HeaderNames is every header name this request carried, folded and sorted.
func (w InboundWebhook) HeaderNames() []string {
	names := make([]string, 0, len(w.headers))
	for name := range w.headers {
		names = append(names, strings.ToLower(name))
	}
	slices.Sort(names)
	return names
}

// String deliberately does NOT render the body. A webhook body carries customer data and this string
// ends up in logs.
func (w InboundWebhook) String() string {
	return fmt.Sprintf("InboundWebhook[method=%s, requestUri=%s, bodyBytes=%d, headers=%v]",
		w.method, w.requestURI, len(w.body), w.HeaderNames())
}
