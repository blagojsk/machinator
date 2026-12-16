package collect

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var certBase = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

type certClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *certClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *certClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newTestCA(t *testing.T) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test root"},
		NotBefore:             certBase.Add(-24 * time.Hour),
		NotAfter:              certBase.Add(10 * 365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return testCA{cert: cert, key: key, pool: pool}
}

func (ca testCA) issue(t *testing.T, names []string, notAfter time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    certBase.Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// serve starts a TLS server presenting cert and returns a dial that reaches it whatever address is asked for.
func serve(t *testing.T, cert tls.Certificate) CertDial {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, srv.Listener.Addr().String())
	}
}

func TestParseCerts(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []CertSpec
		wantErr string
	}{
		{"empty", "", nil, ""},
		{"bare name", "shop.example.com",
			[]CertSpec{{"shop.example.com", DefaultCertAddr}}, ""},
		{"with address and spaces", " a.example.net@10.0.0.1:8443 , b.example.net ",
			[]CertSpec{{"a.example.net", "10.0.0.1:8443"}, {"b.example.net", DefaultCertAddr}}, ""},
		{"address without a port", "a.example.net@127.0.0.1", nil, "a.example.net@127.0.0.1"},
		{"port not a number", "a.example.net@127.0.0.1:https", nil, "a.example.net@127.0.0.1:https"},
		{"port out of range", "a.example.net@127.0.0.1:70000", nil, "70000"},
		{"empty host", "a.example.net@:443", nil, "a.example.net@:443"},
		{"name without a dot", "localhost", nil, "localhost"},
		{"name with upper case", "A.example.net", nil, "A.example.net"},
		{"name with a shell character", "a;b.example.net", nil, "a;b.example.net"},
		{"IPv4 literal", "10.0.0.5", nil, "10.0.0.5"},
		{"IPv4 literal with an address", "10.0.0.5@127.0.0.1:443", nil, "10.0.0.5@127.0.0.1:443"},
		{"trailing dot", "a.example.net.", nil, "a.example.net."},
		{"listed twice", "a.example.net,a.example.net@10.0.0.1:443", nil, "listed twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCerts(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want one naming %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("entry %d = %v, want %v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestCertificatesLookup(t *testing.T) {
	ca := newTestCA(t)
	other := newTestCA(t)
	tests := []struct {
		name      string
		served    func(t *testing.T) tls.Certificate
		advance   time.Duration // moves the clock after the handshake's certificate was made, before lookups
		wantErr   string
		wantAfter time.Duration
	}{
		{"valid", func(t *testing.T) tls.Certificate {
			return ca.issue(t, []string{"site.example.net"}, certBase.Add(60*24*time.Hour))
		}, 0, "", 60 * 24 * time.Hour},
		{"expiring", func(t *testing.T) tls.Certificate {
			return ca.issue(t, []string{"site.example.net"}, certBase.Add(3*24*time.Hour))
		}, 0, "", 3 * 24 * time.Hour},
		{"expired", func(t *testing.T) tls.Certificate {
			return ca.issue(t, []string{"site.example.net"}, certBase.Add(time.Hour))
		}, 2 * time.Hour, "expired", time.Hour},
		{"another name", func(t *testing.T) tls.Certificate {
			return ca.issue(t, []string{"blog.example.com"}, certBase.Add(60*24*time.Hour))
		}, 0, "valid for blog.example.com", 60 * 24 * time.Hour},
		{"untrusted", func(t *testing.T) tls.Certificate {
			return other.issue(t, []string{"site.example.net"}, certBase.Add(60*24*time.Hour))
		}, 0, "unknown authority", 60 * 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &certClock{t: certBase}
			c := NewCertificates([]CertSpec{{"site.example.net", "x:443"}}, ca.pool, serve(t, tt.served(t)), clock.Now)
			clock.advance(tt.advance)
			ctx := context.Background()
			c.Refresh(ctx)
			if tt.wantErr != "" {
				// One failure repeats the last result, which is none yet, so the report waits.
				if got := c.Results(); got != nil {
					t.Fatalf("after one failed lookup Results = %v, want nil", got)
				}
				clock.advance(certRetryInterval)
				c.Refresh(ctx)
			}
			got := c.Results()
			if len(got) != 1 || got[0].Name != "site.example.net" {
				t.Fatalf("Results = %+v", got)
			}
			if tt.wantErr == "" && got[0].Error != "" {
				t.Errorf("error = %q, want none", got[0].Error)
			}
			if tt.wantErr != "" && !strings.Contains(got[0].Error, tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", got[0].Error, tt.wantErr)
			}
			want := certBase.Add(tt.wantAfter)
			if got[0].NotAfter == nil || got[0].NotAfter.Sub(want).Abs() > time.Second {
				t.Errorf("not_after = %v, want about %v", got[0].NotAfter, want)
			}
		})
	}
}

func TestCertificatesNothingListed(t *testing.T) {
	c := NewCertificates(nil, nil, nil, nil)
	c.Refresh(context.Background())
	if got := c.Results(); got == nil || len(got) != 0 {
		t.Errorf("Results = %#v, want a non-nil empty slice", got)
	}
}

func TestCertificatesNoLeaf(t *testing.T) {
	refused := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("refused") }
	clock := &certClock{t: certBase}
	c := NewCertificates([]CertSpec{{"site.example.net", "x:443"}}, nil, refused, clock.Now)
	c.Refresh(context.Background())
	clock.advance(certRetryInterval)
	c.Refresh(context.Background())
	got := c.Results()
	if len(got) != 1 || got[0].NotAfter != nil || got[0].Error != "refused" {
		t.Errorf("Results = %+v, want a refusal with no not_after", got)
	}
}

func TestCertificatesTwoFailuresBeforeAnError(t *testing.T) {
	ca := newTestCA(t)
	good := serve(t, ca.issue(t, []string{"site.example.net"}, certBase.Add(60*24*time.Hour)))
	tests := []struct {
		name      string
		failures  int
		wantError bool
	}{
		{"refused once then fine", 1, false},
		{"refused twice", 2, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &certClock{t: certBase}
			var refuse atomic.Bool
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				if refuse.Load() {
					return nil, errors.New("connection refused")
				}
				return good(ctx, network, addr)
			}
			c := NewCertificates([]CertSpec{{"site.example.net", "x:443"}}, ca.pool, dial, clock.Now)
			ctx := context.Background()
			c.Refresh(ctx)
			first := c.Results()[0]
			if first.Error != "" {
				t.Fatalf("first lookup: %+v", first)
			}

			refuse.Store(true)
			clock.advance(certOKInterval)
			for i := 0; i < tt.failures; i++ {
				c.Refresh(ctx)
				clock.advance(certRetryInterval)
			}
			got := c.Results()[0]
			if tt.wantError != (got.Error != "") {
				t.Fatalf("after %d failures: %+v", tt.failures, got)
			}
			if !tt.wantError && (got.NotAfter == nil || !got.NotAfter.Equal(*first.NotAfter)) {
				t.Errorf("a single failure must repeat the last result: %+v vs %+v", got, first)
			}

			refuse.Store(false)
			c.Refresh(ctx)
			if got := c.Results()[0]; got.Error != "" {
				t.Errorf("after recovery: %+v", got)
			}
		})
	}
}

func TestCertificatesIntervals(t *testing.T) {
	tests := []struct {
		name   string
		fail   bool
		before time.Duration // still not due
		due    time.Duration // due after this much in total
	}{
		{"verified: hourly", false, certOKInterval - time.Minute, certOKInterval},
		{"failed: every five minutes", true, certRetryInterval - time.Second, certRetryInterval},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &certClock{t: certBase}
			var dials atomic.Int32
			dial := func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("down")
			}
			var roots *x509.CertPool
			if !tt.fail {
				ca := newTestCA(t)
				roots = ca.pool
				dial = serve(t, ca.issue(t, []string{"site.example.net"}, certBase.Add(24*time.Hour)))
				inner := dial
				dial = func(ctx context.Context, n, a string) (net.Conn, error) {
					dials.Add(1)
					return inner(ctx, n, a)
				}
			}
			c := NewCertificates([]CertSpec{{"site.example.net", "x:443"}}, roots, dial, clock.Now)
			ctx := context.Background()
			c.Refresh(ctx)
			c.Refresh(ctx)
			if got := dials.Load(); got != 1 {
				t.Fatalf("lookups at once = %d, want 1", got)
			}
			clock.advance(tt.before)
			c.Refresh(ctx)
			if got := dials.Load(); got != 1 {
				t.Fatalf("lookups before due = %d, want 1", got)
			}
			clock.advance(tt.due - tt.before)
			c.Refresh(ctx)
			if got := dials.Load(); got != 2 {
				t.Errorf("lookups when due = %d, want 2", got)
			}
		})
	}
}

func TestCertificatesHangingOriginDoesNotBlockResults(t *testing.T) {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c := NewCertificates([]CertSpec{{"site.example.net", "x:443"}}, nil, dial, nil)
	c.timeout = 200 * time.Millisecond
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Refresh(context.Background())
	}()
	start := time.Now()
	if got := c.Results(); got != nil {
		t.Errorf("Results while the lookup hangs = %v, want nil", got)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Errorf("Results waited %v on a hanging origin", time.Since(start))
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handshake was not bounded by its timeout")
	}
}

func TestCertificatesWatch(t *testing.T) {
	clock := &certClock{t: certBase}
	var dials atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("down")
	}
	c := NewCertificates([]CertSpec{{"site.example.net", "x:443"}}, nil, dial, clock.Now)
	c.tick = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		c.Watch(ctx)
		close(done)
	}()
	waitDials := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for dials.Load() < want {
			if time.Now().After(deadline) {
				t.Fatalf("lookups = %d, want %d", dials.Load(), want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitDials(1)
	time.Sleep(20 * time.Millisecond) // many ticks, none of them due
	if got := dials.Load(); got != 1 {
		t.Fatalf("lookups before the entry is due = %d, want 1", got)
	}
	clock.advance(certRetryInterval)
	waitDials(2)

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not return after its context was cancelled")
	}
}
