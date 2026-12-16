package hub

import (
	"crypto/ed25519"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// vectorSeed is 0x00..0x1f, the seed the two known-answer cases below were
// produced from. A fixed seed rather than a generated key: this file is
// checking an encoding, and an encoding is only checked by comparing it with
// bytes something else produced.
func vectorSeed() ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

const (
	vectorPublic = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAOhB7/zzhC+HXDdGOdLwJln5NYwm6UNXx3chmQSVTG4 machinator vector"

	vectorPrivate = `-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtz
c2gtZWQyNTUxOQAAACADoQe/884Qvh1w3RjnS8CZZ+TWMJulDV8d3IZkElUxuAAA
AJhtYWNobWFjaAAAAAtzc2gtZWQyNTUxOQAAACADoQe/884Qvh1w3RjnS8CZZ+TW
MJulDV8d3IZkElUxuAAAAEAAAQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0e
HwOhB7/zzhC+HXDdGOdLwJln5NYwm6UNXx3chmQSVTG4AAAAEW1hY2hpbmF0b3Ig
dmVjdG9yAQIDBA==
-----END OPENSSH PRIVATE KEY-----
`
)

func TestEncodeDeployKeyMatchesKnownVector(t *testing.T) {
	t.Parallel()
	private := vectorSeed()
	key := encodeDeployKey(private.Public().(ed25519.PublicKey), private, "machinator vector")

	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{name: "public line", got: key.public, want: vectorPublic},
		{name: "private container", got: key.private, want: vectorPrivate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", tc.got, tc.want)
			}
		})
	}
}

// TestDeployKeyIsReadableBySSHKeygen is the check the vector above cannot
// make: that OpenSSH itself accepts the container and derives exactly the
// public line machinator hands out. It is skipped where ssh-keygen is not
// installed, which is the only reason the vector exists as well.
func TestDeployKeyIsReadableBySSHKeygen(t *testing.T) {
	t.Parallel()
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen is not installed")
	}
	private, public, err := NewDeployKey("machinator ci")
	if err != nil {
		t.Fatalf("NewDeployKey: %v", err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, []byte(private), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	out, err := exec.Command(keygen, "-y", "-f", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen -y: %v: %s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != public {
		t.Errorf("ssh-keygen derived %q, want %q", got, public)
	}
}

func TestNewDeployKeyIsFresh(t *testing.T) {
	t.Parallel()
	first, firstPublic, err := NewDeployKey("machinator a")
	if err != nil {
		t.Fatalf("NewDeployKey: %v", err)
	}
	second, secondPublic, err := NewDeployKey("machinator b")
	if err != nil {
		t.Fatalf("NewDeployKey: %v", err)
	}
	if first == second || firstPublic == secondPublic {
		t.Error("two generated keys are the same")
	}
	if !strings.HasSuffix(firstPublic, " machinator a") {
		t.Errorf("public line = %q, want it to end with the comment", firstPublic)
	}
}

// TestDeployKeyIsReadableByCryptoSSH is the other reader of these keys: a
// relay tunnel is opened by the agent with golang.org/x/crypto/ssh, which
// parses the container this package writes rather than shelling out to
// OpenSSH. A key the hub generated and a client that cannot read it would be a
// tunnel that never comes up, reported as a bad key.
func TestDeployKeyIsReadableByCryptoSSH(t *testing.T) {
	t.Parallel()
	private, public, err := NewDeployKey("machinator relay")
	if err != nil {
		t.Fatalf("NewDeployKey: %v", err)
	}
	signer, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	// MarshalAuthorizedKey carries no comment, so the comparison is against
	// the public line without the one machinator appends.
	got := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if want := strings.TrimSuffix(public, " machinator relay"); got != want {
		t.Errorf("x/crypto/ssh derived %q, want %q", got, want)
	}
}
