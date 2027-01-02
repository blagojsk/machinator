package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The page export_events answers with: a tool call is one request and one
// answer held in memory on both sides, so what the route streams is cut into
// pages here.
const (
	defaultExportLimit = 1000
	maxExportLimit     = 5000
)

// errPageFull stops Service.ExportEvents from reading the store once a page
// holds what it was asked for and one more event has shown there is a next.
var errPageFull = errors.New("mcpserver: export page is full")

// errBadCursor is the refusal for a cursor this tool did not issue.
var errBadCursor = errors.New("cursor is not valid")

// exportEventsIn is export_events' argument.
type exportEventsIn struct {
	Since  string `json:"since,omitempty" jsonschema:"where the first page starts: a Go duration such as 30m, a day count such as 7d, or an RFC 3339 time; inclusive, and no lower bound when omitted"`
	Cursor string `json:"cursor,omitempty" jsonschema:"the previous page's next_cursor; the page starts after it, and since is then ignored"`
	Format string `json:"format,omitempty" jsonschema:"jsonl or csv; default jsonl"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many events the page holds, at most 5000; default 1000"`
}

// exportEventsOut is export_events' answer: one page of the export, as the
// route would have written it, and where the next page starts.
type exportEventsOut struct {
	Format     string `json:"format"`
	Count      int    `json:"count"`
	Truncated  bool   `json:"truncated"`
	NextCursor string `json:"next_cursor"`
	Body       string `json:"body"`
}

const descExportEvents = "Export one page of the organization's event log, oldest first, as the audit trail's own " +
	"jsonl or csv text in body. A page is at most limit events; when truncated is true, call again with " +
	"next_cursor as cursor for the next page. Use this for the whole history; list_events is for what happened " +
	"lately."

// exportEvents reads one page of the export through the same Service method
// the route streams from, and stops reading once the page is full.
func (t *toolset) exportEvents(ctx context.Context, _ *mcp.CallToolRequest, in exportEventsIn) (*mcp.CallToolResult, exportEventsOut, error) {
	limit := orDefaultInt(in.Limit, defaultExportLimit)
	if limit < 1 || limit > maxExportLimit {
		return nil, exportEventsOut{}, fmt.Errorf("limit must be between 1 and %d", maxExportLimit)
	}
	format := orDefault(in.Format, "jsonl")
	if format != "jsonl" && format != "csv" {
		return nil, exportEventsOut{}, errors.New("format must be jsonl or csv")
	}
	var (
		since  time.Time
		cursor store.EventCursor
		err    error
	)
	if in.Cursor != "" {
		if cursor, err = decodeEventCursor(in.Cursor); err != nil {
			return nil, exportEventsOut{}, err
		}
	} else if since, err = hub.ParseSince(in.Since, time.Now()); err != nil {
		return nil, exportEventsOut{}, fmt.Errorf("since: %w", err)
	}

	var (
		body  bytes.Buffer
		cw    = csv.NewWriter(&body)
		enc   = json.NewEncoder(&body)
		out   = exportEventsOut{Format: format}
		last  model.Event
		write func(model.Event) error
	)
	if format == "csv" {
		if err := cw.Write(hub.EventCSVHeader); err != nil {
			return nil, exportEventsOut{}, err
		}
		write = func(e model.Event) error { return cw.Write(hub.EventCSVRow(e)) }
	} else {
		write = func(e model.Event) error { return enc.Encode(e) }
	}
	err = t.svc.ExportEvents(ctx, t.caller(ctx), since, cursor, func(e model.Event) error {
		if out.Count == limit {
			out.Truncated = true
			return errPageFull
		}
		if err := write(e); err != nil {
			return err
		}
		out.Count++
		last = e
		return nil
	})
	if err != nil && !errors.Is(err, errPageFull) {
		return nil, exportEventsOut{}, t.toolErr(err, "events")
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, exportEventsOut{}, err
	}
	out.Body = body.String()
	if out.Truncated {
		out.NextCursor = encodeEventCursor(last)
	}
	return nil, out, nil
}

// encodeEventCursor names an event by its instant and its id as one opaque
// string. The instant is written to the microsecond the store keeps.
func encodeEventCursor(e model.Event) string {
	raw := e.At.UTC().Format(time.RFC3339Nano) + "|" + strconv.FormatInt(e.ID, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeEventCursor reads what encodeEventCursor wrote, and refuses anything
// else.
func decodeEventCursor(s string) (store.EventCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.EventCursor{}, errBadCursor
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return store.EventCursor{}, errBadCursor
	}
	when, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return store.EventCursor{}, errBadCursor
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n < 1 {
		return store.EventCursor{}, errBadCursor
	}
	return store.EventCursor{At: when, ID: n}, nil
}
