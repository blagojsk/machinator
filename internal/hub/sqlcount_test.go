package hub

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// sqlCounter counts the statements a client executed against PostgreSQL, by a fragment of their text. It sits
// between the store and the database as a TCP relay and reads the client's side of the wire: a simple query, or a
// bind of a prepared statement whose text an earlier parse named. The test asserts on what the store sent, not on
// what it says it sent.
type sqlCounter struct {
	mu   sync.Mutex
	ran  []string
	addr string
}

func (c *sqlCounter) count(fragment string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, q := range c.ran {
		if strings.Contains(q, fragment) {
			n++
		}
	}
	return n
}

func (c *sqlCounter) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.ran)
}

func (c *sqlCounter) record(q string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ran = append(c.ran, q)
}

func (c *sqlCounter) relay(client, server net.Conn) {
	defer client.Close()
	defer server.Close()
	go io.Copy(client, server)
	// The startup message has no type byte. A client that tried TLS first sends a request for it, which is
	// refused, and then the real one.
	for {
		var size [4]byte
		if _, err := io.ReadFull(client, size[:]); err != nil {
			return
		}
		rest := make([]byte, binary.BigEndian.Uint32(size[:])-4)
		if _, err := io.ReadFull(client, rest); err != nil {
			return
		}
		server.Write(append(size[:], rest...))
		if binary.BigEndian.Uint32(rest) != sslRequestCode {
			break
		}
	}
	prepared := make(map[string]string)
	for {
		var head [5]byte
		if _, err := io.ReadFull(client, head[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(head[1:])-4)
		if _, err := io.ReadFull(client, body); err != nil {
			return
		}
		switch head[0] {
		case 'Q':
			c.record(cstring(body))
		case 'P':
			name := cstring(body)
			prepared[name] = cstring(body[len(name)+1:])
		case 'B':
			portal := cstring(body)
			c.record(prepared[cstring(body[len(portal)+1:])])
		}
		if _, err := server.Write(append(head[:], body...)); err != nil {
			return
		}
	}
}

const sslRequestCode = 80877103

func cstring(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

// newCountedStore opens a store on a database of this test's own, at dsn, through a relay that counts its statements.
func newCountedStore(t *testing.T) (st *store.Store, dsn string, counter *sqlCounter) {
	t.Helper()
	dsn = storetest.DSN(t)
	target, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	counter = &sqlCounter{addr: ln.Addr().String()}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target.Host)
			if err != nil {
				client.Close()
				continue
			}
			go counter.relay(client, server)
		}
	}()
	through := *target
	through.Host = counter.addr
	st, err = store.Open(context.Background(), through.String())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	return st, dsn, counter
}

// newCountedFixture is newFixture over a counted store, with a real notifier so the alerts events open are really
// open.
func newCountedFixture(t *testing.T) (*fixture, *sqlCounter) {
	t.Helper()
	st, dsn, counter := newCountedStore(t)
	c := &clock{now: base}
	st.Clock = c.Now
	org, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	events := &recorder{}
	notifier, err := alert.New(st, alert.Config{Clock: c.Now})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	return &fixture{
		Service: New(st, Config{Clock: c.Now}, &recordingNotifier{recorder: events, EventHandler: notifier}),
		st:      st, org: st.Org(org.ID), orgID: org.ID, clock: c, events: events, dsn: dsn,
	}, counter
}
