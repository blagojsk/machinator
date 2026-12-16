// Package agentaos is the AgentaOS gateway client and its [payments.Provider].
//
// It is the Go rendering of the Java module payments-agentaos of the Java payments adapter, call for
// call: the same endpoints, the same headers, the same request and response shapes, the same
// signature scheme, the same event mapping, the same capabilities, and the same absence of a refund.
// That Java module is the wire reference; it is read from here and never edited from here, and a wire
// change is made there first and mirrored here.
//
// Nothing in machinator calls this yet. It is dormant until the hosted mode, which is built (see
// the hosted-mode spec), wires it, and it imports the standard library and [payments] and nothing
// else.
//
// # There is no API reference
//
// AgentaOS publishes none. The open-source TypeScript SDK @agentaos/pay
// (github.com/AgentaOS/agentaos, packages/pay/src) is the entire specification, and reading a client
// tells you what that client SENDS rather than what the server ACCEPTS. Everything here not read
// verbatim in that source carries a "Provisional:" line in its doc comment naming the evidence it
// rests on — the Go rendering of the Java module's @Provisional annotation, since Go has no
// annotations and a doc comment is what a reader and a tool can both see. TestProvisionalInventory
// asserts the inventory, so one added without thinking fails the tests rather than joining quietly.
//
// Nothing here has ever been exchanged with a real AgentaOS account; the change
// verify-agentaos-adapter is that verification, and it is what would settle every provisional
// element at once.
//
// # Names
//
// Go's convention drops the package name from its own identifiers, so Java's AgentaOsClient is
// [Client], AgentaOsConfig is [Config], AgentaOsPaymentProvider is [Provider], AgentaOsWebhookVerifier
// is [WebhookVerifier], AgentaOsEventType is [EventType] and AgentaOsEventId is [EventID]. The wire —
// paths, headers, field names, event type strings — is untouched by any of that.
package agentaos
