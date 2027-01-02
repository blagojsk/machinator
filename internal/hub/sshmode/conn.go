package sshmode

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// ErrHostKeyChanged is what a connection to a host presenting a key other
// than the pinned one fails with. It is the one dial failure that is not a
// reason to retry: something answered, and it is not what answered last
// time.
var ErrHostKeyChanged = errors.New("ssh host key changed")

// defaultSSHPort mirrors the store's own column default, so a host row
// written before either existed still dials somewhere.
const defaultSSHPort = 22

// dial opens one connection to an SSH host and returns it together with the
// public key the host presented, in authorized_keys line format. The caller
// pins that key when the host had none pinned yet; when it had one, this
// has already refused anything else.
//
// The private key is read here, at connect time, from the path on the hub's
// filesystem the host record names. It is never stored in the database and
// never logged — not the bytes, and not a message that could carry them.
func dial(ctx context.Context, host model.Host, timeout time.Duration) (*ssh.Client, string, error) {
	pem, err := os.ReadFile(host.SSHKeyPath)
	if err != nil {
		return nil, "", fmt.Errorf("sshmode: read key for %s: %w", host.Name, err)
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		// The error is the parser's own description of the file's shape; it
		// carries no key material, and a passphrase-protected key says so.
		return nil, "", fmt.Errorf("sshmode: key at %s for %s: %w", host.SSHKeyPath, host.Name, err)
	}

	var presented string
	cfg := &ssh.ClientConfig{
		User: host.SSHUser,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			presented = AuthorizedKey(key)
			if host.SSHHostKey == "" {
				return nil // first contact: whatever answers is what gets pinned
			}
			if presented != host.SSHHostKey {
				return fmt.Errorf("%w: %s", ErrHostKeyChanged, host.Name)
			}
			return nil
		},
	}

	port := host.SSHPort
	if port <= 0 {
		port = defaultSSHPort
	}
	addr := net.JoinHostPort(host.SSHAddress, strconv.Itoa(port))
	// dctx, not ctx: ctx is runHost's own context, held open for as long as
	// the poller keeps retrying this host, so on its own it bounds nothing.
	// A zero-valued net.Dialer has no timeout either, and an address that
	// silently drops every SYN would otherwise block DialContext for the
	// OS's own TCP timeout -- minutes, not the seconds runHost's backoff
	// expects between attempts.
	dctx, dcancel := context.WithTimeout(ctx, timeout)
	defer dcancel()
	var dialer net.Dialer
	tcp, err := dialer.DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, "", fmt.Errorf("sshmode: dial %s: %w", addr, err)
	}
	// The handshake needs a bound of its own too, or a host that accepts a
	// connection and then says nothing would hold this goroutine forever;
	// dctx is already done by the time this runs, so it cannot serve here.
	if err := tcp.SetDeadline(time.Now().Add(timeout)); err != nil {
		tcp.Close() //nolint:errcheck // the deadline's failure is what is being reported
		return nil, "", fmt.Errorf("sshmode: dial %s: %w", addr, err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(tcp, addr, cfg)
	if err != nil {
		tcp.Close() //nolint:errcheck // the handshake's failure is what is being reported
		return nil, "", fmt.Errorf("sshmode: connect %s@%s: %w", host.SSHUser, addr, err)
	}
	if err := tcp.SetDeadline(time.Time{}); err != nil {
		conn.Close() //nolint:errcheck // as above
		return nil, "", fmt.Errorf("sshmode: connect %s@%s: %w", host.SSHUser, addr, err)
	}
	return ssh.NewClient(conn, chans, reqs), presented, nil
}

// AuthorizedKey renders a public key the way an authorized_keys or
// known_hosts line carries it: the key type, a space, and the key itself in
// base64. It is what `host list` prints and what the database pins, so it is
// exported for the one caller outside this package that has a key in hand.
func AuthorizedKey(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}
