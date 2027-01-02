package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The three resources, each a document a client can read and subscribe to.
const (
	fleetURI        = "machinator://fleet"
	eventsURI       = "machinator://events"
	hostURIPrefix   = "machinator://hosts/"
	hostURITemplate = hostURIPrefix + "{host}"
	jsonMIME        = "application/json"
)

// errReadForbidden is what a token without the read scope is refused with,
// when it reads or subscribes to a resource.
var errReadForbidden = errors.New("forbidden: token lacks read scope")

// requireRead is the first line of every resource handler, before any call to
// Service.
func (t *toolset) requireRead(ctx context.Context) error {
	if !t.caller(ctx).Has(model.ScopeRead) {
		return errReadForbidden
	}
	return nil
}

// addResources registers the three resources on server.
func (t *toolset) addResources(server *mcp.Server) {
	server.AddResource(&mcp.Resource{
		URI: fleetURI, Name: "fleet", MIMEType: jsonMIME,
		Description: "The fleet overview fleet_overview answers: every host's state and what is wrong in the fleet.",
	}, t.readFleet)
	server.AddResource(&mcp.Resource{
		URI: eventsURI, Name: "events", MIMEType: jsonMIME,
		Description: "The organization's recent events, newest first, as list_events answers with its defaults.",
	}, t.readEvents)
	server.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: hostURITemplate, Name: "host", MIMEType: jsonMIME,
		Description: "One host's record and what is wrong on it, as get_host answers; {host} is an id or a name.",
	}, t.readHost)
	t.server = server
}

// document wraps a JSON value as what a resource read answers.
func document(uri string, v any) (*mcp.ReadResourceResult, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: jsonMIME, Text: string(raw)}}}, nil
}

func (t *toolset) readFleet(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	if err := t.requireRead(ctx); err != nil {
		return nil, err
	}
	_, overview, err := t.fleetOverview(ctx, nil, noIn{})
	if err != nil {
		return nil, err
	}
	return document(req.Params.URI, overview)
}

func (t *toolset) readEvents(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	if err := t.requireRead(ctx); err != nil {
		return nil, err
	}
	_, events, err := t.listEvents(ctx, nil, eventsIn{})
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []model.Event{}
	}
	return document(req.Params.URI, events)
}

func (t *toolset) readHost(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	if err := t.requireRead(ctx); err != nil {
		return nil, err
	}
	uri := req.Params.URI
	host, err := t.hostOfURI(ctx, uri)
	if err != nil {
		return nil, err
	}
	detail, stage, err := t.hostState(ctx, host)
	if err != nil {
		return nil, t.toolErr(err, stage+" for host "+host.Name)
	}
	return document(uri, detail)
}

// hostOfURI resolves the {host} of a machinator://hosts/{host} URI through
// Service as the calling principal. A host in another organization and one
// that never existed are the same answer, and so is a URI that is not a host's.
func (t *toolset) hostOfURI(ctx context.Context, uri string) (model.Host, error) {
	name, ok := strings.CutPrefix(uri, hostURIPrefix)
	if ok {
		name, _ = url.PathUnescape(name)
	}
	if !ok || name == "" || strings.Contains(name, "/") {
		return model.Host{}, mcp.ResourceNotFoundError(uri)
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), name)
	if errors.Is(err, store.ErrNotFound) {
		return model.Host{}, mcp.ResourceNotFoundError(uri)
	}
	if err != nil {
		return model.Host{}, t.toolErr(err, "host "+name)
	}
	return host, nil
}

// subscribe is the SDK's SubscribeHandler: it accepts a subscription to one of
// the three URIs, for a token that may read, and hands the session to the registry.
func (t *toolset) subscribe(ctx context.Context, req *mcp.SubscribeRequest) error {
	if err := t.requireRead(ctx); err != nil {
		return err
	}
	uri := req.Params.URI
	hostID := ""
	switch {
	case uri == fleetURI || uri == eventsURI:
	case strings.HasPrefix(uri, hostURIPrefix):
		host, err := t.hostOfURI(ctx, uri)
		if err != nil {
			return err
		}
		hostID = host.ID
	default:
		return mcp.ResourceNotFoundError(uri)
	}
	server := t.server
	return t.registry.subscribe(req.Session, req.Session.Wait, func(ctx context.Context, uri string) error {
		return server.ResourceUpdated(ctx, resourceUpdated(uri))
	}, t.caller(ctx).OrgID, uri, hostID)
}

// unsubscribe is the SDK's UnsubscribeHandler.
func (t *toolset) unsubscribe(_ context.Context, req *mcp.UnsubscribeRequest) error {
	t.registry.unsubscribe(req.Session, req.Params.URI)
	return nil
}
