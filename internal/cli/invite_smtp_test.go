package cli

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// catchAllSMTP accepts plain SMTP on a loopback port and keeps every message it is given.
type catchAllSMTP struct {
	addr string
	mu   sync.Mutex
	rcpt []string
	data []string
}

func startCatchAllSMTP(t *testing.T) *catchAllSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &catchAllSMTP{addr: ln.Addr().String()}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

func (s *catchAllSMTP) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	reply := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	reply("220 fake")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		upper := strings.ToUpper(strings.TrimRight(line, "\r\n"))
		switch {
		case strings.HasPrefix(upper, "RCPT TO:"):
			s.mu.Lock()
			s.rcpt = append(s.rcpt, strings.TrimRight(line, "\r\n"))
			s.mu.Unlock()
			reply("250 ok")
		case upper == "DATA":
			reply("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || strings.TrimRight(l, "\r\n") == "." {
					break
				}
				b.WriteString(l)
			}
			s.mu.Lock()
			s.data = append(s.data, b.String())
			s.mu.Unlock()
			reply("250 accepted")
		case upper == "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}

func (s *catchAllSMTP) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.data...)
}

// TestUserInviteEmail covers `user invite` sending the link through --smtp-url, saying why it did not, and refusing a
// bad --smtp-url.
func TestUserInviteEmail(t *testing.T) {
	t.Setenv("MACHINATOR_SMTP_URL", "")
	t.Setenv("MACHINATOR_HUB_PUBLIC_URL", "")
	dsn := storetest.DSN(t)
	smtp := startCatchAllSMTP(t)
	tests := []struct {
		name    string
		args    []string
		code    int
		says    []string
		message bool
	}{
		{"sent", []string{"--email", "a@example.com", "--public-url", "https://hub.example.com",
			"--smtp-url", "smtp://" + smtp.addr + "?from=hub@example.com"}, exitOK,
			[]string{"sent to a@example.com\n", "link: https://hub.example.com/invite/"}, true},
		{"neither flag", []string{"--email", "b@example.com"}, exitOK,
			[]string{"not sent: no SMTP server configured\n", "link: /invite/"}, false},
		{"no public url", []string{"--email", "c@example.com", "--smtp-url", "smtp://" + smtp.addr + "?from=hub@example.com"},
			exitOK, []string{"not sent: no public URL configured\n"}, false},
		{"a bad smtp url", []string{"--email", "d@example.com", "--smtp-url", "https://mail.example.com?from=a@b.c"},
			exitUsage, []string{"--smtp-url"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := len(smtp.messages())
			args := append([]string{"user", "invite", "--database-url", dsn, "--role", "viewer"}, tc.args...)
			code, stdout, stderr := runCLI(t, args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d; stdout %s stderr %s", code, tc.code, stdout, stderr)
			}
			for _, want := range tc.says {
				if !strings.Contains(stdout+stderr, want) {
					t.Errorf("output lacks %q:\n%s%s", want, stdout, stderr)
				}
			}
			if got := len(smtp.messages()) - before; (got == 1) != tc.message || got > 1 {
				t.Errorf("messages received = %d, want received %v", got, tc.message)
			}
			if tc.message {
				m := smtp.messages()[before]
				if !strings.Contains(m, "https://hub.example.com/invite/") || !strings.Contains(m, "Subject: Invitation to") {
					t.Errorf("message:\n%s", m)
				}
			}
		})
	}
}
