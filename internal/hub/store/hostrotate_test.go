package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

func TestRotateHostTokenIsScoped(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	ctx := context.Background()
	mine, mineToken, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	ssh, err := org.AddSSHHost(ctx, "gw-1", "a", "192.0.2.1", 22, "/nonexistent/key")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	theirs, theirToken, err := st.Org(other.ID).AddHost(ctx, "web-2")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, id string
		ok       bool
	}{
		{"another organization's host", theirs.ID, false},
		{"an SSH host", ssh.ID, false},
		{"an agent host of this one", mine.ID, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			secret, err := org.RotateHostToken(ctx, tt.id)
			if tt.ok != (err == nil) || tt.ok != (secret != "") || (!tt.ok && !errors.Is(err, store.ErrNotFound)) {
				t.Fatalf("a token = %v, error = %v", secret != "", err)
			}
		})
	}
	if _, err := st.HostByToken(ctx, theirToken); err != nil {
		t.Errorf("another organization's token stopped working: %v", err)
	}
	if _, err := st.HostByToken(ctx, mineToken); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the rotated token still resolves: %v", err)
	}
}
