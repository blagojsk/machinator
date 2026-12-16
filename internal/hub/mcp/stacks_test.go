package mcpserver_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The seeded host carries one compose project, "billing", with one running container.
const seededStack = "billing"

func TestStackReads(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))

	t.Run("list_stacks", func(t *testing.T) {
		var got []model.Stack
		decode(t, callTool(t, cs, "list_stacks", map[string]any{"host": host.Name}), &got)
		want, err := f.svc.Stacks(context.Background(), f.principal("reader", model.ScopeRead), host.ID)
		if err != nil || len(want) != 1 {
			t.Fatalf("Stacks = %v, %v, want the seeded stack", want, err)
		}
		if !reflect.DeepEqual(got, want) || got[0].Project != seededStack || got[0].State != model.StackRunning {
			t.Errorf("list_stacks = %+v, want %+v", got, want)
		}
	})
	t.Run("get_stack", func(t *testing.T) {
		var got model.Stack
		decode(t, callTool(t, cs, "get_stack", map[string]any{"host": host.Name, "stack": seededStack}), &got)
		want, err := f.svc.Stack(context.Background(), f.principal("reader", model.ScopeRead), host.ID, seededStack)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("get_stack = %+v, want %+v (%v)", got, want, err)
		}
	})
	t.Run("a host with none lists []", func(t *testing.T) {
		empty := f.onlineHost(t, "empty")
		res := callTool(t, cs, "list_stacks", map[string]any{"host": empty.Name})
		var got []model.Stack
		decode(t, res, &got)
		if got == nil || len(got) != 0 {
			t.Errorf("list_stacks = %+v, want []", got)
		}
	})
	t.Run("get_host carries stacks", func(t *testing.T) {
		var got struct {
			Stacks []model.Stack `json:"stacks"`
		}
		decode(t, callTool(t, cs, "get_host", map[string]any{"host": host.Name}), &got)
		if len(got.Stacks) != 1 || got.Stacks[0].Project != seededStack {
			t.Errorf("get_host stacks = %+v, want [%s]", got.Stacks, seededStack)
		}
		empty, err := f.svc.ResolveHost(context.Background(), f.principal("reader", model.ScopeRead), "empty")
		if err == nil {
			var none struct {
				Stacks []model.Stack `json:"stacks"`
			}
			decode(t, callTool(t, cs, "get_host", map[string]any{"host": empty.Name}), &none)
			if none.Stacks == nil || len(none.Stacks) != 0 {
				t.Errorf("get_host stacks of a host with none = %+v, want []", none.Stacks)
			}
		}
	})
	t.Run("the host resource carries stacks", func(t *testing.T) {
		res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "machinator://hosts/" + host.Name})
		if err != nil {
			t.Fatalf("ReadResource: %v", err)
		}
		if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, `"stacks":[`) ||
			!strings.Contains(res.Contents[0].Text, `"project":"`+seededStack+`"`) {
			t.Errorf("resource = %+v, want stacks naming %s", res.Contents, seededStack)
		}
	})
	t.Run("not found", func(t *testing.T) {
		other, _ := f.seedOther(t)
		for name, args := range map[string]map[string]any{
			"list_stacks, another organization's host": {"host": other.Name},
			"get_stack, another organization's host":   {"host": other.Name, "stack": seededStack},
			"get_stack, a project not on the host":     {"host": host.Name, "stack": "nothing"},
		} {
			tool := strings.SplitN(name, ",", 2)[0]
			res := callTool(t, cs, tool, args)
			if !res.IsError || !strings.Contains(contentText(t, res), "not found") {
				t.Errorf("%s: IsError = %v, content = %q, want not found", name, res.IsError, contentText(t, res))
			}
		}
	})
}

func TestStackVerbTools(t *testing.T) {
	tools := []struct {
		name string
		kind model.CommandKind
	}{
		{"start_stack", model.StartStack},
		{"stop_stack", model.StopStack},
		{"restart_stack", model.RestartStack},
	}
	for _, tt := range tools {
		t.Run(tt.name+" ok", func(t *testing.T) {
			f := newFixture(t)
			host := f.seed(t)
			var ran model.Command
			fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
				ran = cmd
				return model.CommandResult{ID: cmd.ID, OK: true, Output: "from the agent", FinishedAt: time.Now()}
			})
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": host.Name, "stack": seededStack})
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var got model.CommandResult
			decode(t, res, &got)
			if !got.OK || got.Output != "from the agent" || ran.Kind != tt.kind || ran.Target != seededStack {
				t.Errorf("result = %+v, agent was handed %s %q, want ok and %s %s", got, ran.Kind, ran.Target, tt.kind, seededStack)
			}
			events, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventAction})
			named := 0
			for _, e := range events {
				if e.Actor == "actor" && e.Subject == seededStack {
					named++
				}
			}
			if err != nil || named != 1 {
				t.Errorf("action events = %+v (%v), want one naming actor on %s", events, err, seededStack)
			}
		})
		t.Run(tt.name+" forbidden without act scope", func(t *testing.T) {
			f := newFixture(t)
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": "does-not-exist", "stack": seededStack})
			if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
				t.Errorf("IsError = %v, content = %q", res.IsError, contentText(t, res))
			}
		})
		t.Run(tt.name+" not found", func(t *testing.T) {
			f := newFixture(t)
			host := f.seed(t)
			other, _ := f.seedOther(t)
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
			for name, args := range map[string]map[string]any{
				"another organization's host": {"host": other.Name, "stack": seededStack},
				"a project not on the host":   {"host": host.Name, "stack": "nothing"},
			} {
				res := callTool(t, cs, tt.name, args)
				if !res.IsError || !strings.Contains(contentText(t, res), "not found") {
					t.Errorf("%s: IsError = %v, content = %q, want not found", name, res.IsError, contentText(t, res))
				}
			}
		})
		t.Run(tt.name+" invalid name", func(t *testing.T) {
			f := newFixture(t)
			host := f.seed(t)
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": host.Name, "stack": "--force"})
			if !res.IsError || !strings.Contains(contentText(t, res), "invalid name") {
				t.Errorf("IsError = %v, content = %q, want invalid name", res.IsError, contentText(t, res))
			}
		})
		t.Run(tt.name+" not reporting", func(t *testing.T) {
			f := newFixture(t)
			host := f.seed(t)
			if err := f.org.SetHostOnline(context.Background(), host.ID, false); err != nil {
				t.Fatalf("SetHostOnline: %v", err)
			}
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": host.Name, "stack": seededStack})
			if !res.IsError || contentText(t, res) != "host unreachable: not reporting" {
				t.Errorf("IsError = %v, content = %q", res.IsError, contentText(t, res))
			}
		})
	}
}

// TestStackToolDescriptions pins what an AI operator reads before it stops a stack.
func TestStackToolDescriptions(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	descriptions := map[string]string{}
	for _, tool := range res.Tools {
		descriptions[tool.Name] = tool.Description
	}
	tests := []struct{ tool, want string }{
		{"stop_stack", "Nothing is removed"},
		{"stop_stack", "cleanup schedule's prune removes a stopped stack's containers"},
		{"stop_stack", "an all prune their volumes"},
		{"stop_stack", "next deploy"},
		{"stop_stack", "no dependency order"},
		{"start_stack", "no dependency order"},
		{"restart_stack", "no dependency order"},
	}
	for _, tt := range tests {
		t.Run(tt.tool+" says "+tt.want, func(t *testing.T) {
			if !strings.Contains(descriptions[tt.tool], tt.want) {
				t.Errorf("description of %s = %q, want it to say %q", tt.tool, descriptions[tt.tool], tt.want)
			}
		})
	}
}

// TestStackVerbSendsNoProgress calls stop_stack with and without a progress token and finds the same result and no
// progress notification.
func TestStackVerbSendsNoProgress(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "stopped web", FinishedAt: time.Now()}
	})
	cs, log := connectProgress(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
	args := map[string]any{"host": host.Name, "stack": seededStack}
	with := callWithToken(t, cs, "stop_stack", args, "tok-1")
	without := callWithToken(t, cs, "stop_stack", args, nil)
	if n := len(log.all()); n != 0 {
		t.Errorf("%d progress notifications %v, want none", n, log.messages())
	}
	var a, b model.CommandResult
	decode(t, with, &a)
	decode(t, without, &b)
	a.ID, b.ID, a.FinishedAt, b.FinishedAt = "", "", time.Time{}, time.Time{}
	if !a.OK || !reflect.DeepEqual(a, b) {
		t.Errorf("with a token %+v, without %+v, want the same ok result", a, b)
	}
}
