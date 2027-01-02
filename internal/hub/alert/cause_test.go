package alert

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// A recipient the server refuses is told with its code and nothing the server wrote beside it.
func TestARefusedRecipientIsToldWithItsCodeOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		r := bufio.NewReader(conn)
		reply := "220 fake.smtp"
		for {
			if _, err := conn.Write([]byte(reply + "\r\n")); err != nil {
				return
			}
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			reply = "250 ok"
			if strings.HasPrefix(line, "RCPT") {
				reply = "550 no such user on relay.internal"
			}
		}
	}()
	m, err := NewMailer("smtp://" + ln.Addr().String() + "?from=hub@example.com")
	if err != nil {
		t.Fatalf("NewMailer: %v", err)
	}
	err = m.Send(context.Background(), "ops@example.com", "s", "b")
	const want = "alert: the mail server refused the recipient: 550"
	if !errors.Is(err, model.ErrRefused) || err.Error() != want {
		t.Errorf("Send = %v, want the refusal %q", err, want)
	}
}

func TestAChannelWithNoUsableRecipientIsRefused(t *testing.T) {
	sender := &emailSender{mailer: &Mailer{smtp: smtpConfig{addr: "127.0.0.1:1", from: "hub@example.com"}}}
	for _, tc := range []struct{ name, to string }{{"none", ""}, {"a line break", "a@example.com\r\nBcc: b"}} {
		t.Run(tc.name, func(t *testing.T) {
			err := sender.Send(context.Background(), map[string]string{"to": tc.to}, Payload{Title: "t"})
			if !errors.Is(err, model.ErrRefused) {
				t.Errorf("Send = %v, want a refusal", err)
			}
		})
	}
}

func TestAnSMTPURLWithoutAHostOrAPortIsRefused(t *testing.T) {
	for _, url := range []string{
		"smtp://:25?from=a@example.com", "smtp://h?from=a@example.com", "smtp://h:?from=a@example.com",
		"smtp://?from=a@example.com", "smtp://::1:25?from=a@example.com", "smtp://h:25:25?from=a@example.com",
	} {
		if _, err := NewMailer(url); err == nil || !strings.Contains(err.Error(), "needs a host and a port") {
			t.Errorf("NewMailer(%q) = %v, want it refused", url, err)
		}
	}
	for _, url := range []string{"smtp://h:25?from=a@example.com", "smtp://[::1]:25/?from=a@example.com"} {
		if _, err := NewMailer(url); err != nil {
			t.Errorf("NewMailer(%q) = %v, want it taken", url, err)
		}
	}
}

func TestAURLThatDoesNotParseKeepsItsPasswordOut(t *testing.T) {
	for name, url := range map[string]string{
		"a bad escape":                    "smtp://u:PASSSECRET@h:25/%zz?from=a@example.com",
		"a slash in the password":         "smtp://u:PASSSECRET/x@h:25?from=a@example.com",
		"a hash in the password":          "smtp://u:PASSSECRET#x@h:25?from=a@example.com",
		"a question in the password":      "smtp://u:PASSSECRET?x@h:25?from=a@example.com",
		"an at sign and a slash in it":    "smtp://u:ab@PASSSECRET/x@h:25?from=a@example.com",
		"an at sign and a question in it": "smtp://u:ab@PASSSECRET?x@h:25?from=a@example.com",
		"a port before the slash":         "smtp://u:12/PASSSECRET@h:25?from=a@example.com",
		"no scheme":                       "PASSSECRET://h:25?from=a@example.com",
		"an escape in the password":       "smtp://u:PASSSECRET%zz@h:25?from=a@example.com",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewMailer(url)
			if err == nil || strings.Contains(strings.ToUpper(err.Error()), "PASSSECRET") {
				t.Errorf("NewMailer = %v, want an error without the password", err)
			}
		})
	}
}
