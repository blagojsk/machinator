package store_test

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

func listener(proto, address string, port, pid int) model.Listener {
	command := ""
	if pid != 0 {
		command = "nginx: master process"
	}
	return model.Listener{Proto: proto, Address: address, Port: port, PID: pid, Command: command}
}

func TestReplaceListeners(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	t.Run("the first snapshot replaces nothing", func(t *testing.T) {
		previous, err := org.ReplaceListeners(ctx, id, []model.Listener{listener("tcp", "0.0.0.0", 80, 100)})
		if err != nil {
			t.Fatalf("ReplaceListeners: %v", err)
		}
		if previous == nil {
			t.Fatal("ReplaceListeners returned nil, want an empty slice")
		}
		if len(previous) != 0 {
			t.Errorf("previous = %+v, want none", previous)
		}
	})

	t.Run("the second returns the first", func(t *testing.T) {
		next := []model.Listener{listener("tcp", "127.0.0.1", 8080, 200), listener("udp", "0.0.0.0", 53, 300)}
		previous, err := org.ReplaceListeners(ctx, id, next)
		if err != nil {
			t.Fatalf("ReplaceListeners: %v", err)
		}
		if len(previous) != 1 || previous[0] != listener("tcp", "0.0.0.0", 80, 100) {
			t.Fatalf("previous = %+v, want the tcp:80 listener", previous)
		}
		got, err := org.Listeners(ctx, id)
		if err != nil {
			t.Fatalf("Listeners: %v", err)
		}
		// Listeners sorts by proto, address, port: tcp before udp.
		if len(got) != 2 || got[0].Port != 8080 || got[1].Port != 53 {
			t.Fatalf("Listeners = %+v, want tcp:8080 then udp:53", got)
		}
	})
}

// TestReplaceListenersUnownedSocket checks that PID 0 -- an owner the agent
// could not determine -- round-trips as PID 0 and an empty command, not as
// some other sentinel.
func TestReplaceListenersUnownedSocket(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	l := listener("tcp", "::", 443, 0)
	if _, err := org.ReplaceListeners(ctx, id, []model.Listener{l}); err != nil {
		t.Fatalf("ReplaceListeners: %v", err)
	}
	got, err := org.Listeners(ctx, id)
	if err != nil {
		t.Fatalf("Listeners: %v", err)
	}
	if len(got) != 1 || got[0] != l {
		t.Fatalf("Listeners = %+v, want %+v", got, l)
	}
}
