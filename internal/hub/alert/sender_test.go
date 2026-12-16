package alert

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// capture is an httptest handler that decodes one JSON POST body into
// whatever shape a sender test asks for, and remembers the path it was hit
// on -- telegramSender's whole address is in the path, not the body.
type capture struct {
	path string
	body map[string]any
}

func newCaptureServer(t *testing.T, status int) (*httptest.Server, *capture) {
	t.Helper()
	c := &capture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&c.body)
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

func testPayload() Payload {
	// All three of Text, Content and Message carry the same line, the shape
	// Notifier's own payload() builds and the one a real webhook channel
	// receives: a Sender test that set only Text would pass for reasons that
	// have nothing to do with the Sender under test.
	text := "[CRITICAL] web-1: unit nginx.service failed — exit code 1"
	return Payload{Text: text, Content: text, Message: text, Title: "unit_failed on web-1"}
}

func TestWebhookSender(t *testing.T) {
	srv, c := newCaptureServer(t, http.StatusOK)
	s := &webhookSender{client: srv.Client()}

	p := testPayload()
	if err := s.Send(context.Background(), map[string]string{"url": srv.URL}, p); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if c.body["text"] != p.Text || c.body["content"] != p.Text || c.body["message"] != p.Text {
		t.Errorf("body = %+v, want text/content/message all set to %q", c.body, p.Text)
	}

	t.Run("a non-2xx status is an error", func(t *testing.T) {
		bad, _ := newCaptureServer(t, http.StatusInternalServerError)
		s := &webhookSender{client: bad.Client()}
		if err := s.Send(context.Background(), map[string]string{"url": bad.URL}, p); err == nil {
			t.Error("Send succeeded, want an error for a 500")
		}
	})
}

func TestSlackSender(t *testing.T) {
	srv, c := newCaptureServer(t, http.StatusOK)
	s := &slackSender{client: srv.Client()}

	p := testPayload()
	if err := s.Send(context.Background(), map[string]string{"webhook_url": srv.URL}, p); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(c.body) != 1 || c.body["text"] != p.Text {
		t.Errorf("body = %+v, want exactly {\"text\": %q}", c.body, p.Text)
	}
}

func TestDiscordSender(t *testing.T) {
	srv, c := newCaptureServer(t, http.StatusOK)
	s := &discordSender{client: srv.Client()}

	p := testPayload()
	if err := s.Send(context.Background(), map[string]string{"webhook_url": srv.URL}, p); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(c.body) != 1 || c.body["content"] != p.Text {
		t.Errorf("body = %+v, want exactly {\"content\": %q}", c.body, p.Text)
	}
}

func TestTelegramSender(t *testing.T) {
	srv, c := newCaptureServer(t, http.StatusOK)
	s := &telegramSender{client: srv.Client(), baseURL: srv.URL}

	p := testPayload()
	cfg := map[string]string{"bot_token": "123:ABC", "chat_id": "-100987"}
	if err := s.Send(context.Background(), cfg, p); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if c.path != "/bot123:ABC/sendMessage" {
		t.Errorf("path = %q, want /bot123:ABC/sendMessage", c.path)
	}
	if c.body["chat_id"] != "-100987" || c.body["text"] != p.Text {
		t.Errorf("body = %+v", c.body)
	}
	if _, ok := c.body["parse_mode"]; ok {
		t.Error(`body carries "parse_mode", want it left unset`)
	}
}

// fakeSMTP is the minimal server side of the dialogue net/smtp.Client
// drives: a greeting, EHLO with no extensions advertised (so emailSender's
// opportunistic STARTTLS is skipped and the whole exchange stays in plain
// text), MAIL FROM, RCPT TO, DATA terminated by a lone ".", and QUIT. It
// records the envelope and the message it was sent so the test can check
// both without parsing MIME.
//
// With starttls set it offers STARTTLS in the clear and upgrades with cert; with auth set it offers AUTH PLAIN once
// the connection is encrypted (or at once, without starttls) and accepts any credentials. done is closed when the
// connection ends, which is when the fields are safe to read.
type fakeSMTP struct {
	ln        net.Listener
	starttls  bool
	auth      bool
	implicit  bool // TLS from the first byte, as smtps:// does
	cert      tls.Certificate
	connected bool
	done      chan struct{}
	mailFrom  string
	rcptTo    string
	data      string
	authed    bool
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	return startFakeSMTPWith(t, false, false)
}

func startFakeSMTPWith(t *testing.T, starttls, auth bool) *fakeSMTP {
	t.Helper()
	return startFakeSMTPMode(t, starttls, auth, false)
}

func startFakeSMTPMode(t *testing.T, starttls, auth, implicit bool) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeSMTP{ln: ln, starttls: starttls, auth: auth, implicit: implicit, done: make(chan struct{})}
	if starttls || implicit {
		f.cert = selfSignedCert(t)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go f.serveOne(t)
	return f
}

// selfSignedCert is a certificate for 127.0.0.1, valid for the length of a test.
func selfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fake.smtp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// trusting is a tls.Config that trusts the fake server's certificate and nothing else.
func (f *fakeSMTP) trusting(t *testing.T) *tls.Config {
	t.Helper()
	leaf, err := x509.ParseCertificate(f.cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &tls.Config{RootCAs: pool}
}

func (f *fakeSMTP) serveOne(t *testing.T) {
	defer close(f.done)
	raw, err := f.ln.Accept()
	if err != nil {
		return // the listener was closed by the test's cleanup
	}
	f.connected = true
	var conn net.Conn = raw
	if f.implicit {
		conn = tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{f.cert}})
	}
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	encrypted := f.implicit
	reply := func(line string) {
		if _, err := conn.Write([]byte(line + "\r\n")); err != nil {
			t.Errorf("fakeSMTP: write: %v", err)
		}
	}

	reply("220 fake.smtp greeting")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			lines := []string{"fake.smtp at your service"}
			if f.starttls && !encrypted {
				lines = append(lines, "STARTTLS")
			}
			if f.auth && (encrypted || !f.starttls) {
				lines = append(lines, "AUTH PLAIN")
			}
			for i, l := range lines {
				sep := "-"
				if i == len(lines)-1 {
					sep = " "
				}
				reply("250" + sep + l)
			}
		case upper == "STARTTLS":
			reply("220 ready")
			conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{f.cert}})
			r = bufio.NewReader(conn)
			encrypted = true
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			f.authed = true
			reply("235 authenticated")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			f.mailFrom = line[len("MAIL FROM:"):]
			reply("250 ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			f.rcptTo = line[len("RCPT TO:"):]
			reply("250 ok")
		case upper == "DATA":
			reply("354 go ahead")
			var b strings.Builder
			for {
				dataLine, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
				b.WriteString(dataLine)
			}
			f.data = b.String()
			reply("250 message accepted")
		case upper == "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}

func TestEmailSender(t *testing.T) {
	fake := startFakeSMTP(t)
	sender := &emailSender{mailer: &Mailer{smtp: smtpConfig{
		addr: fake.ln.Addr().String(),
		from: "machinator@example.com",
	}}}

	p := testPayload()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sender.Send(ctx, map[string]string{"to": "ops@example.com"}, p); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !strings.Contains(fake.mailFrom, "machinator@example.com") {
		t.Errorf("MAIL FROM = %q, want it to name machinator@example.com", fake.mailFrom)
	}
	if !strings.Contains(fake.rcptTo, "ops@example.com") {
		t.Errorf("RCPT TO = %q, want it to name ops@example.com", fake.rcptTo)
	}
	if !strings.Contains(fake.data, p.Text) {
		t.Errorf("message body = %q, want it to contain %q", fake.data, p.Text)
	}
	if !strings.Contains(fake.data, "Subject: "+p.Title) {
		t.Errorf("message body = %q, want a Subject header of %q", fake.data, p.Title)
	}

	t.Run("no to address is refused before dialing", func(t *testing.T) {
		if err := sender.Send(ctx, map[string]string{}, p); err == nil {
			t.Error("Send succeeded, want an error for a missing to address")
		}
	})
}

func TestParseSMTPURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
		want    smtpConfig
	}{
		{
			"a full smtp url", "smtp://user:pass@mail.example.com:587?from=alerts@example.com", false,
			smtpConfig{addr: "mail.example.com:587", user: "user", pass: "pass", from: "alerts@example.com"},
		},
		{
			"smtps is implicit tls", "smtps://mail.example.com:465?from=alerts@example.com", false,
			smtpConfig{addr: "mail.example.com:465", from: "alerts@example.com", implicit: true},
		},
		{"an unknown scheme is refused", "https://mail.example.com:587?from=a@example.com", true, smtpConfig{}},
		{"a missing port is refused", "smtp://mail.example.com?from=a@example.com", true, smtpConfig{}},
		{"a missing from is refused", "smtp://mail.example.com:587", true, smtpConfig{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSMTPURL(tt.url)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseSMTPURL(%q) succeeded, want an error", tt.url)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSMTPURL(%q): %v", tt.url, err)
			}
			if got != tt.want {
				t.Errorf("parseSMTPURL(%q) = %+v, want %+v", tt.url, got, tt.want)
			}
		})
	}
}

func TestEmailSenderCredentials(t *testing.T) {
	tests := []struct {
		name     string
		user     string
		starttls bool
		auth     bool
		wantErr  string
		wantMail bool
	}{
		{"user, no STARTTLS", "u", false, false, "offers no STARTTLS", false},
		{"user, no STARTTLS, AUTH offered in clear", "u", false, true, "offers no STARTTLS", false},
		{"user, STARTTLS, no AUTH", "u", true, false, "offers no AUTH", false},
		{"user, STARTTLS and AUTH", "u", true, true, "", true},
		{"no user, no STARTTLS", "", false, false, "", true},
		{"no user, STARTTLS", "", true, false, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := startFakeSMTPWith(t, tc.starttls, tc.auth)
			addr := fake.ln.Addr().String()
			sender := &emailSender{mailer: &Mailer{
				smtp: smtpConfig{addr: addr, user: tc.user, pass: "pw", from: "machinator@example.com"},
			}}
			if tc.starttls {
				sender.mailer.tls = fake.trusting(t)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := sender.Send(ctx, map[string]string{"to": "ops@example.com"}, testPayload())
			<-fake.done
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Send: %v", err)
				}
			} else {
				want := "alert: smtp server at " + addr + " " + tc.wantErr
				if err == nil || err.Error() != want {
					t.Fatalf("Send error = %v, want %q", err, want)
				}
			}
			if got := fake.mailFrom != ""; got != tc.wantMail {
				t.Errorf("MAIL FROM received = %v, want %v", got, tc.wantMail)
			}
			if tc.wantMail && tc.user != "" && !fake.authed {
				t.Error("the server saw no AUTH, want the user authenticated before MAIL FROM")
			}
		})
	}
}

// TestParseSMTPURLAcceptsPercentEncodedUserinfo keeps the parser accepting every userinfo a percent-encoding writer
// produces, so a valid URL never stops the hub starting.
func TestParseSMTPURLAcceptsPercentEncodedUserinfo(t *testing.T) {
	tests := []struct{ name, url, user, pass string }{
		{"plain", "smtp://u:pw@h.example.net:587?from=a@example.net", "u", "pw"},
		{"encoded user", "smtp://u%40x:pw@h.example.net:587?from=a@example.net", "u@x", "pw"},
		{"encoded specials", "smtps://u:p%5Ew%7C%23%25%5B%60@h.example.net:465?from=a@example.net", "u", "p^w|#%[`"},
		{"every plain character", "smtp://u:a.b_c~d!e&f(g)h*i+j,k;l=m-n@h.example.net:587?from=a@example.net", "u",
			"a.b_c~d!e&f(g)h*i+j,k;l=m-n"},
		{"no password", "smtp://u:@h.example.net:587?from=a@example.net", "u", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseSMTPURL(tt.url)
			if err != nil {
				t.Fatalf("parseSMTPURL: %v", err)
			}
			if cfg.user != tt.user || cfg.pass != tt.pass {
				t.Errorf("user, pass = %q, %q; want %q, %q", cfg.user, cfg.pass, tt.user, tt.pass)
			}
		})
	}
}

func TestMailerSend(t *testing.T) {
	tests := []struct {
		name     string
		implicit bool
		starttls bool
		user     string
	}{
		{"plain", false, false, ""},
		{"starttls", false, true, ""},
		{"starttls with auth", false, true, "u"},
		{"implicit tls", true, false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := startFakeSMTPMode(t, tc.starttls, tc.user != "", tc.implicit)
			m := &Mailer{smtp: smtpConfig{
				addr: fake.ln.Addr().String(), user: tc.user, pass: "pw", from: "machinator@example.com",
				implicit: tc.implicit,
			}}
			if tc.starttls || tc.implicit {
				m.tls = fake.trusting(t)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := m.Send(ctx, "pat@example.com", "Hello there", "line one\nline two"); err != nil {
				t.Fatalf("Send: %v", err)
			}
			<-fake.done
			if !strings.Contains(fake.mailFrom, "machinator@example.com") {
				t.Errorf("MAIL FROM = %q", fake.mailFrom)
			}
			if !strings.Contains(fake.rcptTo, "pat@example.com") {
				t.Errorf("RCPT TO = %q", fake.rcptTo)
			}
			want := "From: machinator@example.com\r\nTo: pat@example.com\r\nSubject: Hello there\r\n\r\nline one\r\nline two\r\n"
			if fake.data != want {
				t.Errorf("message = %q, want %q", fake.data, want)
			}
		})
	}
}

func TestMailerRefusesLineBreaks(t *testing.T) {
	tests := []struct {
		name, to, subject string
	}{
		{"LF in to", "a@example.com\nBcc: b@example.com", "hi"},
		{"CR in to", "a@example.com\rBcc: b@example.com", "hi"},
		{"LF in subject", "a@example.com", "hi\nBcc: b@example.com"},
		{"CRLF in subject", "a@example.com", "hi\r\nBcc: b@example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := startFakeSMTP(t)
			m := &Mailer{smtp: smtpConfig{addr: fake.ln.Addr().String(), from: "machinator@example.com"}}
			if err := m.Send(context.Background(), tc.to, tc.subject, "body"); err == nil {
				t.Fatal("Send succeeded, want a refusal")
			}
			_ = fake.ln.Close()
			<-fake.done
			if fake.connected {
				t.Error("the server saw a connection, want the refusal before any dial")
			}
		})
	}

	t.Run("an email channel whose to holds a line break fails its delivery", func(t *testing.T) {
		fake := startFakeSMTP(t)
		s := &emailSender{mailer: &Mailer{smtp: smtpConfig{addr: fake.ln.Addr().String(), from: "m@example.com"}}}
		err := s.Send(context.Background(), map[string]string{"to": "a@example.com\r\nBcc: b@example.com"}, testPayload())
		if err == nil || !strings.Contains(err.Error(), "line break") {
			t.Fatalf("Send error = %v, want the line-break refusal", err)
		}
		_ = fake.ln.Close()
		<-fake.done
		if fake.connected {
			t.Error("the server saw a connection")
		}
	})
}

func TestNewMailerAndNotifierMailer(t *testing.T) {
	if _, err := NewMailer("https://mail.example.com:587?from=a@example.com"); err == nil {
		t.Error("NewMailer accepted a bad scheme")
	}
	m, err := NewMailer("smtp://mail.example.com:587?from=a@example.com")
	if err != nil || m == nil {
		t.Fatalf("NewMailer = %v, %v", m, err)
	}
	n, err := New(nil, Config{SMTPURL: "smtp://mail.example.com:587?from=a@example.com"})
	if err != nil || n.Mailer() == nil {
		t.Fatalf("New with a URL: mailer %v, err %v", n.Mailer(), err)
	}
	n, err = New(nil, Config{})
	if err != nil || n.Mailer() != nil {
		t.Fatalf("New without a URL: mailer %v, err %v", n.Mailer(), err)
	}
}
