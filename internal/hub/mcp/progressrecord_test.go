package mcpserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
)

// TestSDKSendsResourceUpdates is the in-memory check of the notification the
// package is built on: a server sends a resource update to a subscribed client.
func TestSDKSendsResourceUpdates(t *testing.T) {
	updated := make(chan string, 1)
	subscribed := make(chan struct{}, 1)
	server := mcp.NewServer(&mcp.Implementation{Name: "sdk", Version: "v0"}, &mcp.ServerOptions{
		SubscribeHandler:   func(context.Context, *mcp.SubscribeRequest) error { subscribed <- struct{}{}; return nil },
		UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil },
	})
	server.AddResource(&mcp.Resource{URI: "x://a", Name: "a"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{}, nil
	})
	cs := connectWith(t, server, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) {
			updated <- r.Params.URI
		},
	})
	if err := cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: "x://a"}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	<-subscribed
	if err := server.ResourceUpdated(context.Background(), &mcp.ResourceUpdatedNotificationParams{URI: "x://a"}); err != nil {
		t.Fatalf("ResourceUpdated: %v", err)
	}
	select {
	case uri := <-updated:
		if uri != "x://a" {
			t.Errorf("updated %q", uri)
		}
	case <-time.After(5 * time.Second):
		t.Error("no resource update")
	}
}

// TestTheLimitsAreTheSpecsLimits holds the two numbers the spec and the
// README state to the package's constants.
func TestTheLimitsAreTheSpecsLimits(t *testing.T) {
	tests := []struct {
		name      string
		got, want time.Duration
	}{
		{"the coalescing interval", mcpserver.CoalesceInterval, 5 * time.Second},
		{"the subscription cap", time.Duration(mcpserver.MaxSubscriptions), 32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("%s = %v, want %v", tt.name, tt.got, tt.want)
			}
		})
	}
}
