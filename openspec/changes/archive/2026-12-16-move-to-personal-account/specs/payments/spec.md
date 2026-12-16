## MODIFIED Requirements

### Requirement: The Java adapter is the wire reference

`internal/payments` and `internal/payments/agentaos` SHALL mirror the Java payments adapter
(modules `payments-core` and `payments-agentaos`) call for call: the same names, the same fields, the same rules,
the same paths, headers, request and response shapes, signature scheme, event mapping and capabilities. Where Go
has no equivalent construct, the difference SHALL be named where it is made: a constructor that throws becomes a
`Validate` method, a sealed interface becomes an unexported marker method, an `Optional<T>` becomes `(T, bool)`,
and an exception becomes an error value.

#### Scenario: A Go construct stands in for a Java one by a named rule
- **WHEN** a Java construct in `payments-core` or `payments-agentaos` has no Go equivalent
- **THEN** the Go code names the substitution at the point it is made — a `Validate` method for a throwing
  constructor, an unexported marker method for a sealed interface, `(T, bool)` for an `Optional<T>`, or an error
  value for an exception
