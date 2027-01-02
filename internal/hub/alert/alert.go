// Package alert turns events into notifications. It is the hub's notifier:
// given a model.Event, it keeps one open alert per (kind, host, subject) in
// the store and delivers one notification when an alert opens and one when
// it resolves, to every channel a route matches. It consumes events and
// nothing else — it never reads a report, and it never imports internal/hub,
// so the hub can call it through an interface without either package
// depending on the other.
package alert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// defaultHTTPTimeout bounds a webhook, Slack, Discord or Telegram call that
// New wires up no HTTPClient for. Ten seconds is generous for a POST of a few
// hundred bytes and short enough that a dead endpoint never holds up event
// handling for long.
const defaultHTTPTimeout = 10 * time.Second

// eventPairs is the vocabulary from the hub spec's alerting requirement: every
// opening event kind and the kind that resolves it. It is the one place that
// pairing is written down; everything else in this file is derived from it.
var eventPairs = []struct{ opens, resolves string }{
	{model.EventHostOffline, model.EventHostOnline},
	{model.EventUnitFailed, model.EventUnitRecovered},
	{model.EventContainerExited, model.EventContainerRecovered},
	{model.EventContainerUnhealthy, model.EventContainerHealthy},
	{model.EventStackDegraded, model.EventStackRecovered},
	{model.EventUnitRestarted, model.EventUnitSteady},
	{model.EventContainerRestarted, model.EventContainerSteady},
	{model.EventTimersUnknown, model.EventTimersKnown},
	{model.EventUpdatesPending, model.EventUpdatesApplied},
	{model.EventRebootPending, model.EventRebootDone},
	{model.EventCertExpiring, model.EventCertRenewed},
	{model.EventCertInvalid, model.EventCertValid},
	{model.EventDiskHigh, model.EventDiskNormal},
	{model.EventCheckDown, model.EventCheckUp},
	{model.EventSubscriptionLapsed, model.EventSubscriptionActivated},
	{model.EventRuleFired, model.EventRuleCleared},
	{model.EventRunbookPending, model.EventRunbookDecided},
}

// exemptKinds are the events no snooze ever holds, each with the event that
// resolves it: a pending runbook run waits on a person to approve it and a
// lapsed subscription waits on one to renew, and a snooze meant to quiet noisy
// alerts must not hide a request that waits on someone. Their alerts never get
// a held_by, so a resolution needs no special case for them.
var exemptKinds = map[string]bool{
	model.EventRunbookPending:        true,
	model.EventRunbookDecided:        true,
	model.EventSubscriptionLapsed:    true,
	model.EventSubscriptionActivated: true,
}

// resolvingKind maps a resolving event's kind to the opening kind it
// resolves. opensAlert is the set of kinds that open an alert. Both are built
// once from eventPairs, so Handle never has to know the pairing itself.
var resolvingKind, opensAlert = buildKindMaps()

func buildKindMaps() (map[string]string, map[string]bool) {
	resolving := make(map[string]string, len(eventPairs))
	opens := make(map[string]bool, len(eventPairs))
	for _, p := range eventPairs {
		resolving[p.resolves] = p.opens
		opens[p.opens] = true
	}
	return resolving, opens
}

// DefaultWebhookChannelName is the channel MACHINATOR_HUB_WEBHOOK becomes.
const DefaultWebhookChannelName = "default-webhook"

// EnsureDefaultWebhookChannel creates DefaultWebhookChannelName in the
// default organization (store.DefaultOrgID), with a route for warning-and-up
// on every kind and every host, the first time url is set and no channel of
// that name exists yet there. It is what lets MACHINATOR_HUB_WEBHOOK keep
// working after channels and routes replaced the single webhook URL: called
// once at startup, before or after that it is an ordinary channel, and
// removing it (`channel remove`) retires it for good — this is never called
// again to recreate what an operator deliberately removed.
//
// MACHINATOR_HUB_WEBHOOK is a hub-wide setting from before organizations
// existed, so the channel it becomes belongs to the one organization every
// hub had before there could be more than one; a hub with several
// organizations that wants the webhook elsewhere creates its own channel
// through `channel add --org` instead.
func EnsureDefaultWebhookChannel(ctx context.Context, st *store.Store, url string) error {
	if url == "" {
		return nil
	}
	org := st.Org(store.DefaultOrgID)
	if _, err := org.ChannelByName(ctx, DefaultWebhookChannelName); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("alert: look up %s channel: %w", DefaultWebhookChannelName, err)
	}
	ch, err := org.AddChannel(ctx, model.Channel{
		Name:    DefaultWebhookChannelName,
		Kind:    model.ChannelWebhook,
		Config:  map[string]string{"url": url},
		Enabled: true,
	})
	if err != nil {
		return fmt.Errorf("alert: create %s channel: %w", DefaultWebhookChannelName, err)
	}
	if _, err := org.AddRoute(ctx, model.Route{ChannelID: ch.ID, MinSeverity: model.Warning}); err != nil {
		return fmt.Errorf("alert: create route for %s channel: %w", DefaultWebhookChannelName, err)
	}
	return nil
}

// Config is everything New needs to build a Notifier.
type Config struct {
	// SMTPURL is MACHINATOR_SMTP_URL: smtp://user:pass@host:port?from=addr, or
	// smtps:// for implicit TLS. Empty disables the email sender — a channel
	// of kind email then fails every delivery, logged and recorded like any
	// other channel's failure.
	SMTPURL    string
	HTTPClient *http.Client     // nil → client with a 10s timeout
	Logger     *slog.Logger     // nil → discard
	Clock      func() time.Time // nil → time.Now
}

// Notifier consumes events, keeps the open-alert bookkeeping in the store,
// and delivers a notification to every channel a route matches when an alert
// opens or resolves.
type Notifier struct {
	store   *store.Store
	senders map[model.ChannelKind]Sender
	mailer  *Mailer
	logger  *slog.Logger
	clock   func() time.Time
}

// New builds a Notifier over st. st is never modified by New; every write
// happens later, one event at a time, through Handle.
//
// The only failure New can return is an unparseable SMTPURL: everything else
// a Config can carry has a working zero value.
func New(st *store.Store, cfg Config) (*Notifier, error) {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	senders := map[model.ChannelKind]Sender{
		model.ChannelWebhook:  &webhookSender{client: cfg.HTTPClient},
		model.ChannelSlack:    &slackSender{client: cfg.HTTPClient},
		model.ChannelDiscord:  &discordSender{client: cfg.HTTPClient},
		model.ChannelTelegram: &telegramSender{client: cfg.HTTPClient, baseURL: telegramAPIBase},
	}
	var mailer *Mailer
	if cfg.SMTPURL != "" {
		var err error
		mailer, err = NewMailer(cfg.SMTPURL)
		if err != nil {
			return nil, err
		}
		senders[model.ChannelEmail] = &emailSender{mailer: mailer}
	}
	return &Notifier{
		mailer:  mailer,
		store:   st,
		senders: senders,
		logger:  cfg.Logger,
		clock:   cfg.Clock,
	}, nil
}

// Mailer is the SMTP sender built from Config.SMTPURL, or nil when none was configured.
func (n *Notifier) Mailer() *Mailer { return n.mailer }

// Handle implements the hub's EventHandler: it is called once per stored
// event, with the organization the event belongs to. An event that neither
// opens nor resolves an alert — model.EventAction or a kind this package does
// not know — is not an error, only nothing to do.
//
// The alert bookkeeping is written through that organization's own handle, so
// two organizations whose hosts share a unit name keep two alerts and one of
// them cannot resolve the other's.
func (n *Notifier) Handle(ctx context.Context, orgID string, e model.Event) error {
	if openKind, ok := resolvingKind[e.Kind]; ok {
		return n.handleResolving(ctx, orgID, e, openKind)
	}
	if opensAlert[e.Kind] {
		return n.handleOpening(ctx, orgID, e)
	}
	return nil
}

// handleOpening opens the alert e's kind belongs to, or, if one is already
// open for the same host and subject, does nothing: the repeat is exactly
// what "one open alert per key" is for. Only a newly created alert is worth
// telling anyone about, and not even that while a snooze holds it: the alert
// opens all the same, marked with the snooze that holds it, and notifies when
// that snooze is lifted or ends (Release).
func (n *Notifier) handleOpening(ctx context.Context, orgID string, e model.Event) error {
	key := alertKey(e.Kind, e.HostID, e.Subject)
	openedAt := e.At
	if openedAt.IsZero() {
		openedAt = n.clock()
	}
	heldBy := n.holdingSnooze(ctx, orgID, e)
	created, err := n.store.Org(orgID).OpenAlert(ctx, store.Alert{
		Key:      key,
		Kind:     e.Kind,
		HostID:   e.HostID,
		Subject:  e.Subject,
		OpenedAt: openedAt,
		Severity: e.Severity,
		Message:  e.Message,
		HeldBy:   heldBy,
	})
	if err != nil {
		return fmt.Errorf("alert: open %q: %w", key, err)
	}
	if !created {
		return nil
	}
	if heldBy != "" {
		n.logger.Info("alert: notification held by a snooze", "key", key, "snooze", heldBy)
		return nil
	}
	n.notify(ctx, orgID, e.Kind, e.HostID, e.Severity, n.payload(ctx, orgID, e.Kind, e, false))
	// last_notified is bookkeeping about the alert, not about any one
	// delivery's success, so it is recorded once the fan-out to every channel
	// is done, whether or not every one of them succeeded.
	if err := n.store.Org(orgID).TouchAlert(ctx, key, n.clock()); err != nil {
		n.logger.Error("alert: touch alert failed", "key", key, "error", err)
	}
	return nil
}

// holdingSnooze is the id of the snooze that holds e's notification, or "" if
// it goes out: an exempt kind, no covering snooze, a deciding unsnooze, or a
// severity at or above the deciding snooze's floor. A snooze that cannot be
// read lets the notification through: an alert nobody hears about is worse
// than one that was meant to be quiet.
func (n *Notifier) holdingSnooze(ctx context.Context, orgID string, e model.Event) string {
	if exemptKinds[e.Kind] {
		return ""
	}
	now := n.clock()
	snoozes, err := n.store.Org(orgID).ActiveSnoozes(ctx, now)
	if err != nil {
		n.logger.Error("alert: read snoozes, notifying", "kind", e.Kind, "error", err)
		return ""
	}
	decider := model.DecideSnooze(snoozes, e.HostID, e.Subject, now)
	if decider == nil || !decider.Holds(e.Severity) {
		return ""
	}
	return decider.ID
}

// Release notifies about an alert that was held and has been let through: its
// snooze ended, was removed, or an unsnooze now covers it. The payload is
// rebuilt from the alert's own kind, host, subject, severity, message and
// opened_at, never from events, which retention has long since pruned, and
// carries released: true. It implements hub.AlertReleaser; the hub has
// already cleared held_by and set last_notified, so the one notification is
// decided by that write and not by this call.
func (n *Notifier) Release(ctx context.Context, orgID string, a store.Alert) {
	e := model.Event{
		At:       a.OpenedAt,
		HostID:   a.HostID,
		Kind:     a.Kind,
		Subject:  a.Subject,
		Message:  a.Message,
		Severity: a.Severity,
	}
	p := n.payload(ctx, orgID, a.Kind, e, false)
	p.Released = true
	n.notify(ctx, orgID, a.Kind, a.HostID, a.Severity, p)
}

// Closed tells every channel a resolution of the alert would reach that a person closed it. The payload is a
// resolution's, its event the opening one's kind and subject with a message that says who. It implements
// hub.AlertCloser; the row is closed by whoever calls it.
func (n *Notifier) Closed(ctx context.Context, orgID string, a store.Alert, by string) {
	e := model.Event{
		At:       timeOr(a.ResolvedAt, n.clock()),
		HostID:   a.HostID,
		Kind:     a.Kind,
		Subject:  a.Subject,
		Message:  "closed by " + by,
		Severity: model.Info,
		Actor:    by,
	}
	n.notify(ctx, orgID, a.Kind, a.HostID, model.Critical, n.payload(ctx, orgID, a.Kind, e, true))
}

func timeOr(t *time.Time, def time.Time) time.Time {
	if t == nil {
		return def
	}
	return *t
}

// OpeningKinds returns every event kind that opens an alert.
func OpeningKinds() []string {
	kinds := make([]string, 0, len(eventPairs))
	for _, p := range eventPairs {
		kinds = append(kinds, p.opens)
	}
	return kinds
}

// handleResolving closes the alert that openKind opened for e's host and
// subject, if one is still open. A recovery with nothing open to resolve is
// the ordinary case after a hub restart, not news, so it notifies no one.
// Neither does the resolution of an alert a snooze held.
func (n *Notifier) handleResolving(ctx context.Context, orgID string, e model.Event, openKind string) error {
	key := alertKey(openKind, e.HostID, e.Subject)
	resolvedAt := e.At
	if resolvedAt.IsZero() {
		resolvedAt = n.clock()
	}
	existed, held, err := n.store.Org(orgID).ResolveAlertHeld(ctx, key, resolvedAt)
	if err != nil {
		return fmt.Errorf("alert: resolve %q: %w", key, err)
	}
	if !existed {
		return nil
	}
	// Nobody heard a held alert open, so telling them it closed is noise; an
	// alert that did notify has people waiting for its all-clear, and a snooze
	// added since does not take it away. What the snoozes are now is not asked.
	if held {
		n.logger.Info("alert: resolution of a held alert is silent", "key", key)
		return nil
	}
	// Critical always clears a route's floor: a resolution should reach every
	// channel that heard about the alert opening, not fewer just because the
	// recovery event itself is graded Info. The route match still uses
	// openKind, not e.Kind, so a route scoped to "unit_failed" catches its
	// own "unit_recovered" too — the payload's own alertKind does the same,
	// for the same reason.
	n.notify(ctx, orgID, openKind, e.HostID, model.Critical, n.payload(ctx, orgID, openKind, e, true))
	return nil
}

// notify delivers p to every channel in the organization a route matches for
// kind, hostID and severity. A channel with no sender for its kind, or
// whose sender fails, is logged and recorded as a notification_failed event
// naming the channel — and never retried: v1 relies on the next alert to
// prove the channel works again.
//
// notification_failed is written straight to the store, bypassing the hub's
// Emit, which is what keeps a channel that fails on every kind of event from
// feeding its own failure back through Handle and generating another one. It
// carries the same organization as the event that triggered it, through the
// same org-scoped handle.
func (n *Notifier) notify(ctx context.Context, orgID, kind, hostID string, severity model.Severity, p Payload) {
	org := n.store.Org(orgID)
	channels, err := org.ChannelsForEvent(ctx, kind, hostID, severity)
	if err != nil {
		n.logger.Error("alert: match channels", "kind", kind, "error", err)
		return
	}
	for _, ch := range channels {
		if err := n.sendToChannel(ctx, ch, p); err != nil {
			n.logger.Error("alert: notify channel failed", "channel", ch.Name, "kind", ch.Kind, "error", err)
			if _, err := org.AddEvent(ctx, model.Event{
				Kind:     model.EventNotificationFailed,
				Subject:  ch.Name,
				Message:  deliveryText(err),
				Severity: model.Warning,
			}); err != nil {
				n.logger.Error("alert: record notification_failed", "channel", ch.Name, "error", err)
			}
		}
	}
}

// deliveryText is what a notification_failed event says about err: its own text only when it is a refusal.
func deliveryText(err error) string {
	if errors.Is(err, model.ErrRefused) {
		return err.Error()
	}
	return "the delivery failed; the hub's log has the cause"
}

// sendToChannel looks up ch.Kind's Sender and hands it p. A channel of a
// kind with no sender — email with no MACHINATOR_SMTP_URL configured — fails
// every delivery the same way a dead webhook does.
func (n *Notifier) sendToChannel(ctx context.Context, ch model.Channel, p Payload) error {
	sender, ok := n.senders[ch.Kind]
	if !ok {
		return model.Refused(fmt.Errorf("alert: no sender configured for channel kind %q", ch.Kind))
	}
	return sender.Send(ctx, ch.Config, p)
}

// SendTest delivers a test notification straight to channelID in orgID, the
// same delivery sendToChannel gives a real alert, bypassing every route. It
// is what lets an operator — through POST /api/channels/{id}/test or
// test_channel — confirm a channel's config works without waiting for an
// event to match one of its routes. It implements hub.ChannelTester.
func (n *Notifier) SendTest(ctx context.Context, orgID string, channelID int64) error {
	ch, err := n.store.Org(orgID).ChannelByID(ctx, channelID)
	if err != nil {
		return fmt.Errorf("alert: test channel %d: %w", channelID, err)
	}
	return n.sendToChannel(ctx, ch, testNotificationPayload())
}

// testNotificationPayload is what SendTest delivers: a fixed line every
// channel kind can render regardless of alert history, so a failure it
// turns up is about the channel's own config and never about which alert
// happened to be picked.
func testNotificationPayload() Payload {
	const text = "[TEST] this is a test notification from machinator"
	return Payload{
		Text:     text,
		Content:  text,
		Message:  text,
		Title:    "machinator test notification",
		Severity: model.Info,
	}
}

// alertKey is the store.Alert key for an opening kind, a host and a subject:
// "<openingKind>|<HostID>|<Subject>". HostID and Subject are both allowed to
// be empty — a check has no host, a host- or disk-level event has no subject
// — and an empty segment is still a distinct key from a non-empty one, since
// the separators stay in place either way.
func alertKey(openingKind, hostID, subject string) string {
	return openingKind + "|" + hostID + "|" + subject
}

// Payload is the JSON body sent to a webhook channel, and the source of the
// one line every other kind sends. Text, Content and Message carry the same
// line so Slack ("text"), Discord ("content") and ntfy ("message") all
// render a plain webhook channel without a translator.
type Payload struct {
	Text     string         `json:"text"`
	Content  string         `json:"content"`
	Message  string         `json:"message"`
	Title    string         `json:"title"`
	Severity model.Severity `json:"severity"`
	Resolved bool           `json:"resolved"`
	Released bool           `json:"released,omitempty"` // a held alert let through when its snooze ended or was lifted
	Host     string         `json:"host,omitempty"`     // host name, looked up from the event's HostID
	Event    model.Event    `json:"event"`
}

// payload builds the notification body for e. alertKind identifies the alert
// this notification is about — the opening kind, the same one the store keys
// the alert by — which is why it is passed separately from e.Kind: for a
// resolution, e.Kind is the recovery kind, but the alert it closes is still
// named by the kind that opened it.
func (n *Notifier) payload(ctx context.Context, orgID, alertKind string, e model.Event, resolved bool) Payload {
	host := n.hostName(ctx, orgID, e.HostID)
	text := line(e, host, resolved)
	title := alertKind
	if resolved {
		title += " resolved"
	}
	if host != "" {
		title += " on " + host
	}
	return Payload{
		Text:     text,
		Content:  text,
		Message:  text,
		Title:    title,
		Severity: e.Severity,
		Resolved: resolved,
		Host:     host,
		Event:    e,
	}
}

// hostName looks up the name of hostID, falling back to the id itself when
// the host cannot be found — a host removed after the event that named it is
// not a reason to lose the notification. A check's event carries no host at
// all, which is the empty string this returns unchanged.
func (n *Notifier) hostName(ctx context.Context, orgID, hostID string) string {
	if hostID == "" {
		return ""
	}
	h, err := n.store.Org(orgID).HostByID(ctx, hostID)
	if err != nil {
		return hostID
	}
	return h.Name
}

// line renders the text under Text, Content and Message: a tag, the host if
// there is one, what changed, and the event's own message. The tag is the
// event's own severity, upper-cased, for an opening — "[CRITICAL]" — and the
// fixed word "[RESOLVED]" for a resolution, regardless of the recovery
// event's severity, so a critical outage and its all-clear read as a pair.
func line(e model.Event, host string, resolved bool) string {
	tag := "[" + strings.ToUpper(string(e.Severity)) + "]"
	if resolved {
		tag = "[RESOLVED]"
	}
	what := describe(e.Kind, e.Subject)
	if host == "" {
		return fmt.Sprintf("%s %s — %s", tag, what, e.Message)
	}
	return fmt.Sprintf("%s %s: %s — %s", tag, host, what, e.Message)
}

// describe turns a kind and a subject into the clause between the host and
// the message: "unit nginx.service failed", "check api down", "disk high".
// Every kind in eventPairs is two words joined by "_"; the subject, when
// there is one, goes between them.
func describe(kind, subject string) string {
	noun, verb, ok := strings.Cut(kind, "_")
	if !ok {
		return kind
	}
	if subject == "" {
		return noun + " " + verb
	}
	return noun + " " + subject + " " + verb
}
