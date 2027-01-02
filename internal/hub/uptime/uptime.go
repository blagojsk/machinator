// Package uptime probes HTTP endpoints on a schedule and turns what it finds
// into check results and check_down / check_up events. It is the hub's own
// client of internal/hub/store: given a store to read checks from and record
// results into, and a sink to hand events to, it runs the probing loop and
// nothing else. It never imports internal/hub — the hub decides what an
// event does once it has one — which is what lets the two be built side by
// side.
package uptime

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// EventSink receives the checker's events. The hub's Service implements it
// with exactly this signature.
type EventSink interface {
	// Emit hands one event to the sink, in the organization whose check
	// produced it.
	Emit(ctx context.Context, orgID string, e model.Event) error
}

// Config is everything New needs beyond the store and the sink. Every field
// has a zero value that works, so a caller only sets what it wants to change.
type Config struct {
	HTTPClient  *http.Client     // nil means a client with no global timeout (each probe carries its own from the check) and Go's default redirect limit of 10
	Logger      *slog.Logger     // nil means a logger that discards everything
	Clock       func() time.Time // nil means time.Now
	ReloadEvery time.Duration    // how often the check list is re-read from the store; <= 0 means 30s
	UserAgent   string           // "" means "machinator-uptime"
}

// Checker probes every enabled check the store holds, in every organization,
// one goroutine per check, and keeps that set of goroutines in step with the
// store as checks are added, removed, enabled, disabled or edited. It is one
// checker for the whole hub, which is why it reads the check list across
// organizations and then writes each result back through the organization its
// check belongs to.
type Checker struct {
	store       *store.Store
	sink        EventSink
	http        *http.Client
	logger      *slog.Logger
	clock       func() time.Time
	reloadEvery time.Duration
	userAgent   string
}

// New builds a Checker that reads checks from st, records results into st,
// and hands events to sink. It does nothing until Run is called.
func New(st *store.Store, sink EventSink, cfg Config) *Checker {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	reloadEvery := cfg.ReloadEvery
	if reloadEvery <= 0 {
		reloadEvery = 30 * time.Second
	}
	userAgent := cfg.UserAgent
	if userAgent == "" {
		userAgent = "machinator-uptime"
	}
	return &Checker{
		store:       st,
		sink:        sink,
		http:        httpClient,
		logger:      logger,
		clock:       clock,
		reloadEvery: reloadEvery,
		userAgent:   userAgent,
	}
}
