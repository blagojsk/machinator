package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// readDocument reads a resource and returns its one text content decoded.
func readDocument(t *testing.T, cs *mcp.ClientSession, uri string) any {
	t.Helper()
	res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		t.Fatalf("ReadResource(%s): %v", uri, err)
	}
	if len(res.Contents) != 1 || res.Contents[0].MIMEType != "application/json" {
		t.Fatalf("ReadResource(%s) = %+v, want one application/json content", uri, res.Contents)
	}
	var doc any
	if err := json.Unmarshal([]byte(res.Contents[0].Text), &doc); err != nil {
		t.Fatalf("resource %s is not JSON: %v: %s", uri, err, res.Contents[0].Text)
	}
	return doc
}

// structured is a tool result's structured content as plain JSON values.
func structured(t *testing.T, res *mcp.CallToolResult) any {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return v
}

func TestResourcesAnswerWhatTheToolsAnswer(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	reader := f.principal("reader", model.ScopeRead)
	cs := connect(t, mcpserver.NewServer(f.svc, reader, "v-test", nil))

	tests := []struct {
		name string
		uri  string
		tool string
		args map[string]any
	}{
		{"the fleet", "machinator://fleet", "fleet_overview", nil},
		{"the events", "machinator://events", "list_events", nil},
		{"a host by id", "machinator://hosts/" + host.ID, "get_host", map[string]any{"host": host.ID}},
		{"a host by name", "machinator://hosts/" + host.Name, "get_host", map[string]any{"host": host.Name}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if res.IsError {
				t.Fatalf("%s: IsError, content = %v", tt.tool, res.Content)
			}
			got, want := readDocument(t, cs, tt.uri), structured(t, res)
			for _, doc := range []any{got, want} {
				if m, ok := doc.(map[string]any); ok {
					delete(m, "generated_at")
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("resource %s\n  %v\nthe tool %s answers\n  %v", tt.uri, got, tt.tool, want)
			}
		})
	}

	t.Run("a host read by id and by name is the same document", func(t *testing.T) {
		byID := readDocument(t, cs, "machinator://hosts/"+host.ID)
		byName := readDocument(t, cs, "machinator://hosts/"+host.Name)
		if !reflect.DeepEqual(byID, byName) {
			t.Errorf("by id %v, by name %v", byID, byName)
		}
	})

	t.Run("the catalogue is two resources and one template", func(t *testing.T) {
		list, err := cs.ListResources(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListResources: %v", err)
		}
		var uris []string
		for _, r := range list.Resources {
			uris = append(uris, r.URI)
		}
		if len(uris) != 2 || !contains(uris, "machinator://fleet") || !contains(uris, "machinator://events") {
			t.Errorf("resources = %v, want the fleet and the events", uris)
		}
		templates, err := cs.ListResourceTemplates(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListResourceTemplates: %v", err)
		}
		if len(templates.ResourceTemplates) != 1 || templates.ResourceTemplates[0].URITemplate != "machinator://hosts/{host}" {
			t.Errorf("templates = %+v, want machinator://hosts/{host}", templates.ResourceTemplates)
		}
	})
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestEmptyOrganizationEventsAreAnEmptyList(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "machinator://events"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if got := res.Contents[0].Text; got != "[]" {
		t.Errorf("an organization with no events answers %q, want []", got)
	}
}

func TestResourcesRefuseATokenWithoutTheReadScope(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	for _, scopes := range [][]model.Scope{nil, {model.ScopeAct}} {
		cs := connect(t, mcpserver.NewServer(f.svc, f.principal("nobody", scopes...), "v-test", nil))
		for _, uri := range []string{"machinator://fleet", "machinator://events", "machinator://hosts/" + host.ID} {
			t.Run(strings.Join(scopeNames(scopes), "+")+" "+uri, func(t *testing.T) {
				_, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
				if err == nil || !strings.Contains(err.Error(), "forbidden: token lacks read scope") {
					t.Errorf("ReadResource = %v, want forbidden: token lacks read scope", err)
				}
				err = cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: uri})
				if err == nil || !strings.Contains(err.Error(), "forbidden: token lacks read scope") {
					t.Errorf("Subscribe = %v, want forbidden: token lacks read scope", err)
				}
			})
		}
	}
}

func scopeNames(scopes []model.Scope) []string {
	out := []string{"no-scope"}
	for _, s := range scopes {
		out = append(out, string(s))
	}
	return out
}

func TestResourceNotFoundIsOneAnswer(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	foreign, _ := f.seedOther(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))

	uris := []string{
		"machinator://hosts/" + foreign.ID,
		"machinator://hosts/" + foreign.Name,
		"machinator://hosts/no-such-host",
		"machinator://hosts/",
		"machinator://hosts/a/b",
		"machinator://nothing",
	}
	var first *jsonrpc.Error
	for _, uri := range uris {
		t.Run(uri, func(t *testing.T) {
			_, readErr := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
			subErr := cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: uri})
			for kind, err := range map[string]error{"read": readErr, "subscribe": subErr} {
				var rpc *jsonrpc.Error
				if !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams || rpc.Message != "Resource not found" {
					t.Fatalf("%s = %v, want the protocol's resource-not-found error", kind, err)
				}
				if first == nil {
					first = rpc
				}
				if rpc.Code != first.Code || rpc.Message != first.Message {
					t.Errorf("%s answered %d %q, the others %d %q", kind, rpc.Code, rpc.Message, first.Code, first.Message)
				}
			}
		})
	}
}
