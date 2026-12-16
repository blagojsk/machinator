package agentaos

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

const (
	eventIDPrefix    = "agentaos_"
	eventIDHexLength = 32
)

// EventID is the identifier this adapter puts on an AgentaOS event, because AgentaOS puts none on it
// itself.
//
// [payments.EventHeader.EventID] is what a consumer keys its idempotency on, so it cannot be absent
// and it cannot be random — a fresh id per delivery would turn every redelivery into a second event
// and a subscriber into two. AgentaOS's payloads carry no event id, so one is derived:
//
//	eventId = "agentaos_" + first 32 hex characters of
//	          SHA-256( type + "\n" + resourceId + "\n" + signatureTimestamp )
//
// where type is the payload's own type string, resourceId is the identifier of the thing the event is
// about — the session id for a checkout, the transaction id for a send, the subscription id for a
// subscription.* — and signatureTimestamp is the t= element of the x-agentaos-signature header, in
// seconds.
//
// Those three fields, and not the body, because two genuinely different events can share a body: a
// subscription cancelled and re-cancelled sends the same JSON twice. And not a counter or a clock
// read, because either would make the same delivery a different event on each attempt.
//
// What this rests on: that a redelivery re-sends the timestamp it was first signed at rather than
// signing afresh. If AgentaOS re-signs, ids will differ between attempts and a consumer must dedupe on
// the payload instead. Nothing in the SDK says which, and only a real account can settle it.
//
// Provisional: AgentaOS webhook payloads carry no event id; this identifier is this library's own
// construction, and its stability across a redelivery assumes AgentaOS re-sends the signature
// timestamp it first signed with, which nothing in packages/pay/src states either way.
func EventID(eventType, resourceID string, signatureTimestamp int64) string {
	material := eventType + "\n" + resourceID + "\n" + strconv.FormatInt(signatureTimestamp, 10)
	sum := sha256.Sum256([]byte(material))
	return eventIDPrefix + hex.EncodeToString(sum[:])[:eventIDHexLength]
}
