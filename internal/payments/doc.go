// Package payments is the provider-neutral SPI: the model, the events, the refusals.
//
// It is the Go rendering of the Java module payments-core of the Java payments adapter, and that module
// is the reference. Every name, every field and every rule here is the one it states; where Go has no
// equivalent of a Java construct the difference is named at the point it is made, so a reader holding
// both can tell a translation from a decision.
//
// Three of those differences are structural and worth stating once:
//
//   - A Java constructor that throws becomes a Validate method plus a check at the boundary that
//     would have thrown. A Go value is always constructible, so the invariant travels with the value
//     rather than guarding its creation.
//   - A Java sealed interface becomes an interface with an unexported marker method. Only this package
//     can implement [Event], which is what "sealed" buys; what it does not buy is Java's exhaustive
//     switch, so a consumer's type switch needs a default that says "a variant this build does not
//     know" rather than one that guesses.
//   - Every operation answers (value, error) instead of throwing. The exception family becomes the
//     error family, and errors.As is what a caller reaches for where Java catches.
//
// Nothing here has any dependency beyond the standard library, and that is the package's promise
// rather than a nice-to-have — the same promise payments-core makes on the JVM.
package payments
