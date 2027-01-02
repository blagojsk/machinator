package model

import "regexp"

// A domain is a hostname, lower-case, each label 1-63 characters of letters,
// digits and hyphens and not starting or ending with one.
var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// ValidDomain reports whether s is a hostname a certificate can be watched
// for. Upper case is refused rather than folded: DNS does not care, but
// this is the same rule every other name in the vocabulary follows -- reject
// before use, never sanitise.
func ValidDomain(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	return domainPattern.MatchString(s)
}
