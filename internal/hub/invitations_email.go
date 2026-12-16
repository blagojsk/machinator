package hub

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Mailer is the one thing Service needs to send an email: the SMTP sender the hub already runs for notification
// channels, kept an interface so internal/hub does not import internal/hub/alert.
type Mailer interface {
	// Send delivers body to the address to under subject.
	Send(ctx context.Context, to, subject, body string) error
}

const (
	mailNameMax      = 40
	mailNameFallback = "an organization"
)

// mailName cuts an organization's name down to what is safe to put in a message the hub signs with its own From
// address: a name is free text, so everything but letters, combining marks, digits, spaces and "-_&'" becomes a space.
// The dot goes too, since a mail client turns "evil.example" into a link.
func mailName(organization string) string {
	var b strings.Builder
	for _, r := range organization {
		switch {
		case unicode.IsLetter(r), unicode.IsMark(r), unicode.IsNumber(r), r == '-', r == '_', r == '&', r == '\'':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	name := []rune(strings.Join(strings.Fields(b.String()), " "))
	if len(name) > mailNameMax {
		name = name[:mailNameMax]
	}
	if out := strings.TrimSpace(string(name)); out != "" {
		return out
	}
	return mailNameFallback
}

// invitationEmail returns the subject and the plain-text body of an invitation. The link is on a line of its own
// and is the only address in the message.
func invitationEmail(organization, role, link string, expires time.Time) (subject, body string) {
	name := mailName(organization)
	subject = "Invitation to " + name + " on machinator"
	body = fmt.Sprintf("You have been invited to join \"%s\" on machinator as %s.\n\n"+
		"Open this link to accept the invitation:\n\n%s\n\n"+
		"The link works once and expires on %s.\n\n"+
		"If you were not expecting this invitation, you can ignore this email.\n",
		name, role, link, expires.UTC().Format("2006-01-02 15:04 UTC"))
	return subject, body
}
