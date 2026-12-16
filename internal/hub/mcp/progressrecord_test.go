package mcpserver_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
)

// TestSDKSendsProgressAndResourceUpdates is the in-memory check of the two
// notifications the package is built on: a server session sends a progress
// notification, and a server sends a resource update to a subscribed client.
func TestSDKSendsProgressAndResourceUpdates(t *testing.T) {
	progress := make(chan *mcp.ProgressNotificationParams, 1)
	updated := make(chan string, 1)
	subscribed := make(chan struct{}, 1)
	server := mcp.NewServer(&mcp.Implementation{Name: "sdk", Version: "v0"}, &mcp.ServerOptions{
		SubscribeHandler:   func(context.Context, *mcp.SubscribeRequest) error { subscribed <- struct{}{}; return nil },
		UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil },
	})
	server.AddResource(&mcp.Resource{URI: "x://a", Name: "a"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{}, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "work"}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		err := req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: req.Params.GetProgressToken(), Progress: 1, Total: 2, Message: "half",
		})
		return &mcp.CallToolResult{}, nil, err
	})
	cs := connectWith(t, server, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) { progress <- r.Params },
		ResourceUpdatedHandler: func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) {
			updated <- r.Params.URI
		},
	})
	if err := cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: "x://a"}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	<-subscribed
	params := &mcp.CallToolParams{Name: "work"}
	params.SetProgressToken("tok")
	if _, err := cs.CallTool(context.Background(), params); err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if err := server.ResourceUpdated(context.Background(), &mcp.ResourceUpdatedNotificationParams{URI: "x://a"}); err != nil {
		t.Fatalf("ResourceUpdated: %v", err)
	}
	select {
	case p := <-progress:
		if p.ProgressToken != "tok" || p.Progress != 1 || p.Total != 2 || p.Message != "half" {
			t.Errorf("progress = %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Error("no progress notification")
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

// TestTheLimitsAreTheSpecsLimits holds the four numbers the spec and the
// README state to the package's constants.
func TestTheLimitsAreTheSpecsLimits(t *testing.T) {
	tests := []struct {
		name      string
		got, want time.Duration
	}{
		{"the progress window", mcpserver.ProgressWindow, 10 * time.Minute},
		{"the re-read interval", mcpserver.ProgressReread, 15 * time.Second},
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

// TestAProgressTokenIsNeverStored searches the package's own sources: the token
// is read in progress.go, from the request, and held by the call's own value
// there; no other file touches one.
func TestAProgressTokenIsNeverStored(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "progress.go" {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "ProgressToken") {
			t.Errorf("%s mentions a progress token; only progress.go may", name)
		}
	}
	src, err := os.ReadFile("progress.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"registry", "map[", "sync."} {
		if strings.Contains(string(src), field) {
			t.Errorf("progress.go holds %q, which would keep a token past its call", field)
		}
	}
}
