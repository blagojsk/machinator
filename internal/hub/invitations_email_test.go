package hub

import (
	"strings"
	"testing"
	"time"
)

func TestMailName(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"ampersand kept", "Acme & Sons", "Acme & Sons"},
		{"apostrophe, hyphen and digit kept", "O'Neil-2", "O'Neil-2"},
		{"colon, slash and dot become spaces", "Locked: visit evil.example/now", "Locked visit evil example now"},
		{"a url holds no colon, slash or dot", "https://evil.example", "https evil example"},
		{"line breaks and a tab", "Acme\r\nBcc:\tx", "Acme Bcc x"},
		{"cyrillic", "Ацме Компания", "Ацме Компания"},
		{"devanagari with vowel signs", "नमस्ते दुनिया", "नमस्ते दुनिया"},
		{"thai with tone marks", "สวัสดี ครับ น้ำ", "สวัสดี ครับ น้ำ"},
		{"cut to forty", strings.Repeat("a", 200), strings.Repeat("a", 40)},
		{"cut then trimmed", strings.Repeat("a", 39) + " bbb", strings.Repeat("a", 39)},
		{"punctuation alone", "!!! ... ???", "an organization"},
		{"empty", "", "an organization"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := mailName(tc.in); got != tc.want {
				t.Errorf("mailName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestInvitationEmail(t *testing.T) {
	const link = "https://hub.example.com/invite/abc123"
	expires := time.Date(2026, 12, 21, 9, 5, 0, 0, time.FixedZone("CET", 3600))
	tests := []struct {
		name, org, role, wantSubject, wantBody string
	}{
		{
			"owner", "Acme", "owner", "Invitation to Acme on machinator",
			"You have been invited to join \"Acme\" on machinator as owner.\n\n" +
				"Open this link to accept the invitation:\n\n" + link + "\n\n" +
				"The link works once and expires on 2026-12-21 08:05 UTC.\n\n" +
				"If you were not expecting this invitation, you can ignore this email.\n",
		},
		{
			"viewer, a space and an apostrophe", "Sam's Shop", "viewer", "Invitation to Sam's Shop on machinator",
			"You have been invited to join \"Sam's Shop\" on machinator as viewer.\n\n" +
				"Open this link to accept the invitation:\n\n" + link + "\n\n" +
				"The link works once and expires on 2026-12-21 08:05 UTC.\n\n" +
				"If you were not expecting this invitation, you can ignore this email.\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			subject, body := invitationEmail(tc.org, tc.role, link, expires)
			if subject != tc.wantSubject {
				t.Errorf("subject = %q, want %q", subject, tc.wantSubject)
			}
			if body != tc.wantBody {
				t.Errorf("body = %q, want %q", body, tc.wantBody)
			}
			if n := strings.Count(body, link); n != 1 {
				t.Errorf("the link appears %d times, want once", n)
			}
			if !strings.Contains(body, "\n"+link+"\n") {
				t.Error("the link is not on a line of its own")
			}
		})
	}

	t.Run("a hostile name leaves one address and no line break in the message", func(t *testing.T) {
		for _, org := range []string{
			"Your account is locked, visit https://evil.example/now",
			"Acme\r\nBcc: x@example.com",
			"https://evil.example",
			"ftp://a\tb\nc",
		} {
			subject, body := invitationEmail(org, "viewer", link, expires)
			if n := strings.Count(body, "://"); n != 1 {
				t.Errorf("%q: body holds %d occurrences of ://, want 1", org, n)
			}
			if strings.ContainsAny(subject, "\r\n") {
				t.Errorf("%q: subject %q holds a line break", org, subject)
			}
			if strings.Contains(subject, "://") || strings.Contains(subject, ".") {
				t.Errorf("%q: subject %q holds an address", org, subject)
			}
		}
	})
}
