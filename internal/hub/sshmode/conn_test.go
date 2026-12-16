package sshmode

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/sshmode/sshtest"
)

func TestDialPinsAndVerifiesTheHostKey(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})

	t.Run("first contact reports the key to pin", func(t *testing.T) {
		client, key, err := dial(t.Context(), fakeHostRecord(t, f, ""), 10*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer client.Close()
		if key != f.HostKeyPub {
			t.Errorf("presented key = %q, want %q", key, f.HostKeyPub)
		}
	})

	t.Run("the pinned key is accepted", func(t *testing.T) {
		client, _, err := dial(t.Context(), fakeHostRecord(t, f, f.HostKeyPub), 10*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		client.Close()
	})

	t.Run("any other key is refused", func(t *testing.T) {
		other := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIB3sTHl2GRFvVJ7cJDgQ4h1p9nfvKcQqf0uJnG0kFqXc"
		_, _, err := dial(t.Context(), fakeHostRecord(t, f, other), 10*time.Second)
		if !errors.Is(err, ErrHostKeyChanged) {
			t.Fatalf("dial with a different pinned key: %v, want ErrHostKeyChanged", err)
		}
	})
}

func TestDialRejectsAnUnusableKeyFile(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})

	tests := []struct {
		name string
		path func(t *testing.T) string
	}{
		{"missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") }},
		{"not a key", func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "id_ed25519")
			if err := os.WriteFile(path, []byte("hello\n"), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			return path
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := fakeHostRecord(t, f, "")
			host.SSHKeyPath = tt.path(t)
			if _, _, err := dial(t.Context(), host, 10*time.Second); err == nil {
				t.Fatal("dial returned no error")
			}
		})
	}
}

func TestDialRejectsAnUnknownClientKey(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	other := sshtest.New(t, sshtest.Options{})

	host := fakeHostRecord(t, f, "")
	host.SSHKeyPath = other.ClientKeyPath // a good key, for a different host
	if _, _, err := dial(t.Context(), host, 10*time.Second); err == nil {
		t.Fatal("dial with an unauthorized key returned no error")
	}
}
