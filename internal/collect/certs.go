package collect

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// DefaultCertAddr is where a certificate entry without an address is dialled: the proxy on this host.
const DefaultCertAddr = "127.0.0.1:443"

// The lookup rhythm is fixed, not a setting: a verified entry is looked up again an hour after its last lookup, a
// failed one after five minutes, and a handshake is bounded by ten seconds. certTick is how often Watch looks at
// which entries are due.
const (
	certOKInterval    = time.Hour
	certRetryInterval = 5 * time.Minute
	certTimeout       = 10 * time.Second
	certTick          = 30 * time.Second
	certMaxError      = 300
)

// CertSpec is one entry of --certs: a DNS name, and the address whose handshake it is looked up through.
type CertSpec struct {
	Name string // sent as SNI and checked against the served leaf
	Addr string // host:port
}

// ParseCerts splits a comma-separated list of name[@host:port] entries. A bare name means DefaultCertAddr. A name
// that is not a DNS name, an address that does not parse as host:port with a numeric port, and a name listed twice
// are refused, each naming its entry.
func ParseCerts(list string) ([]CertSpec, error) {
	var specs []CertSpec
	seen := map[string]bool{}
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, addr, hasAddr := strings.Cut(entry, "@")
		if !model.ValidDomain(name) || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
			return nil, fmt.Errorf("certificate %q: the name must be a DNS name with a dot", entry)
		}
		if !hasAddr {
			addr = DefaultCertAddr
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" || strings.ContainsAny(host, " \t") {
			return nil, fmt.Errorf("certificate %q: the address must be host:port", entry)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("certificate %q: the port must be a number from 1 to 65535", entry)
		}
		if seen[name] {
			return nil, fmt.Errorf("certificate %q is listed twice", name)
		}
		seen[name] = true
		specs = append(specs, CertSpec{Name: name, Addr: addr})
	}
	return specs, nil
}

// CertDial opens the connection a certificate lookup handshakes over.
type CertDial func(ctx context.Context, network, addr string) (net.Conn, error)

// Certificates looks up the certificate each entry serves, beside the reports and never inside them: Watch owns
// the handshakes, Results only reads what they found.
type Certificates struct {
	roots *x509.CertPool
	dial  CertDial
	now   func() time.Time

	// timeout bounds one handshake; a field so a test need not wait ten seconds on a hanging origin.
	timeout time.Duration
	// tick is how often Watch looks for due entries; a field so a test need not wait half a minute.
	tick time.Duration

	mu      sync.Mutex
	entries []*certEntry
}

// certEntry is one listed name's cache.
type certEntry struct {
	spec     CertSpec
	have     bool              // a result exists to report
	result   model.Certificate // what reports carry
	failures int               // consecutive failed lookups
	next     time.Time         // when the entry is due again
}

// NewCertificates returns the lookups for specs. A nil roots means the system roots, a nil dial a net.Dialer and a
// nil now time.Now.
func NewCertificates(specs []CertSpec, roots *x509.CertPool, dial CertDial, now func() time.Time) *Certificates {
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	if now == nil {
		now = time.Now
	}
	c := &Certificates{roots: roots, dial: dial, now: now, timeout: certTimeout, tick: certTick}
	for _, s := range specs {
		c.entries = append(c.entries, &certEntry{spec: s})
	}
	return c
}

// Watch looks every entry up at once and then each again when it is due, until ctx is done.
func (c *Certificates) Watch(ctx context.Context) {
	ticker := time.NewTicker(c.tick)
	defer ticker.Stop()
	for {
		c.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Refresh looks up every entry that is due, concurrently, and returns when the last handshake has finished.
func (c *Certificates) Refresh(ctx context.Context) {
	now := c.now()
	var wg sync.WaitGroup
	for _, e := range c.entries {
		c.mu.Lock()
		due := !now.Before(e.next)
		c.mu.Unlock()
		if !due {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := c.lookup(ctx, e.spec)
			c.settle(e, got)
		}()
	}
	wg.Wait()
}

// settle records one lookup. A failure becomes the entry's reported result only when the lookup before it failed
// too, so a proxy restart does not raise an alert; until then, or with nothing yet to repeat, the entry says
// nothing new.
func (c *Certificates) settle(e *certEntry, got model.Certificate) {
	at := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if got.Error == "" {
		e.failures = 0
		e.result, e.have = got, true
		e.next = at.Add(certOKInterval)
		return
	}
	e.failures++
	if e.failures >= 2 {
		e.result, e.have = got, true
	}
	e.next = at.Add(certRetryInterval)
}

// Results is what the last lookups found, one per entry in the order listed: [] for no entries, and nil until
// every entry has a result to report, so a report never drops an entry it has not looked up yet.
func (c *Certificates) Results() []model.Certificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]model.Certificate, 0, len(c.entries))
	for _, e := range c.entries {
		if !e.have {
			return nil
		}
		r := e.result
		if r.NotAfter != nil {
			t := *r.NotAfter
			r.NotAfter = &t
		}
		out = append(out, r)
	}
	return out
}

// lookup handshakes with one entry's address, with its name as SNI, and verifies what it is served. The handshake
// skips crypto/tls's own verification and VerifyConnection does it, so the leaf's NotAfter is read even when the
// verification fails: an expired, untrusted or wrong-name certificate is an error, never accepted.
func (c *Certificates) lookup(ctx context.Context, spec CertSpec) model.Certificate {
	out := model.Certificate{Name: spec.Name}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	conn, err := c.dial(ctx, "tcp", spec.Addr)
	if err != nil {
		out.Error = shortError(err)
		return out
	}
	defer conn.Close()

	var leaf *x509.Certificate
	conf := &tls.Config{
		ServerName: spec.Name,
		// Verified by VerifyConnection below, which is what lets the leaf be read when the chain does not verify.
		InsecureSkipVerify: true,
		Time:               c.now,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("the server sent no certificate")
			}
			leaf = cs.PeerCertificates[0]
			inter := x509.NewCertPool()
			for _, ic := range cs.PeerCertificates[1:] {
				inter.AddCert(ic)
			}
			_, err := leaf.Verify(x509.VerifyOptions{
				DNSName:       spec.Name,
				Roots:         c.roots,
				Intermediates: inter,
				CurrentTime:   c.now(),
			})
			return err
		},
	}
	err = tls.Client(conn, conf).HandshakeContext(ctx)
	if leaf != nil {
		na := leaf.NotAfter.UTC()
		out.NotAfter = &na
	}
	if err != nil {
		out.Error = shortError(err)
	}
	return out
}

// shortError is err's text bounded to certMaxError bytes, since it travels in every report.
func shortError(err error) string {
	s := err.Error()
	if len(s) > certMaxError {
		s = s[:certMaxError]
	}
	return s
}
