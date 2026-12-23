package hub

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// ListChannels returns the principal's organization's notification channels.
func (s *Service) ListChannels(ctx context.Context, p model.Principal) ([]model.Channel, error) {
	return s.org(p).ListChannels(ctx)
}

// ResolveChannel finds a channel by id or, failing that, by name, inside the
// principal's organization — the same rule ResolveCheck applies to a check.
func (s *Service) ResolveChannel(ctx context.Context, p model.Principal, idOrName string) (model.Channel, error) {
	if id, err := strconv.ParseInt(idOrName, 10, 64); err == nil {
		c, err := s.org(p).ChannelByID(ctx, id)
		if err != nil {
			return model.Channel{}, fmt.Errorf("channel %q: %w", idOrName, err)
		}
		return c, nil
	}
	c, err := s.org(p).ChannelByName(ctx, idOrName)
	if err != nil {
		return model.Channel{}, fmt.Errorf("channel %q: %w", idOrName, err)
	}
	return c, nil
}

// AddChannel creates a channel and records who created it. Creating a
// channel changes what the hub does, so it is an action and it names its
// actor — the principal's own name, never a name a caller supplied.
func (s *Service) AddChannel(ctx context.Context, p model.Principal, c model.Channel) (model.Channel, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Channel{}, err
	}
	created, err := s.org(p).AddChannel(ctx, c)
	if err != nil {
		return model.Channel{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  created.Name,
		Message:  fmt.Sprintf("channel %s (%s) added by %s", created.Name, created.Kind, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return created, nil
}

// DeleteChannel removes a channel, and with it every route that pointed at
// it, and records who removed it. The channel is read first so the event can
// name it: after the delete there is nothing left to ask.
func (s *Service) DeleteChannel(ctx context.Context, p model.Principal, id int64) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	c, err := org.ChannelByID(ctx, id)
	if err != nil {
		return fmt.Errorf("channel %d: %w", id, err)
	}
	if err := org.DeleteChannel(ctx, id); err != nil {
		return err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  c.Name,
		Message:  fmt.Sprintf("channel %s removed by %s", c.Name, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return nil
}

// ChannelTestResult is what TestChannel returns: whether the delivery itself
// succeeded and, if not, why. A channel's own failure — a dead webhook, a
// wrong bot token — is not a reason to fail the whole request, the same
// posture a restart's own model.CommandResult takes toward the tool it ran.
type ChannelTestResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// TestChannel delivers a test notification straight to channel id in the
// principal's organization, bypassing every route, and records who asked
// for it. The record is written whether or not the delivery succeeded: the
// request happened either way, and its outcome is the caller's to read from
// the returned result.
func (s *Service) TestChannel(ctx context.Context, p model.Principal, id int64) (ChannelTestResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return ChannelTestResult{}, err
	}
	c, err := s.org(p).ChannelByID(ctx, id)
	if err != nil {
		return ChannelTestResult{}, fmt.Errorf("channel %d: %w", id, err)
	}
	tester, ok := s.handler.(ChannelTester)
	if !ok {
		return ChannelTestResult{}, errors.New("hub: no notifier configured to test channels")
	}
	res := ChannelTestResult{OK: true}
	if err := tester.SendTest(ctx, p.OrgID, id); err != nil {
		res.OK = false
		res.Error = s.storedText(err, "the delivery", "channel", c.Name)
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  c.Name,
		Message:  fmt.Sprintf("channel %s tested by %s", c.Name, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return res, nil
}

// ListRoutes returns the principal's organization's routes.
func (s *Service) ListRoutes(ctx context.Context, p model.Principal) ([]model.Route, error) {
	return s.org(p).ListRoutes(ctx)
}

// AddRoute creates a route and records who created it, naming the channel it
// points at rather than the raw id a log line would otherwise carry.
func (s *Service) AddRoute(ctx context.Context, p model.Principal, r model.Route) (model.Route, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Route{}, err
	}
	org := s.org(p)
	ch, err := org.ChannelByID(ctx, r.ChannelID)
	if err != nil {
		err = fmt.Errorf("channel %d: %w", r.ChannelID, err)
		if errors.Is(err, store.ErrNotFound) {
			err = model.Refused(err)
		}
		return model.Route{}, err
	}
	created, err := org.AddRoute(ctx, r)
	if err != nil {
		return model.Route{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  ch.Name,
		Message:  fmt.Sprintf("route %d to channel %s added by %s", created.ID, ch.Name, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return created, nil
}

// DeleteRoute removes a route and records who removed it. The route and its
// channel are read first so the event can name the channel: after the
// delete there is nothing left to ask.
func (s *Service) DeleteRoute(ctx context.Context, p model.Principal, id int64) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	r, err := org.RouteByID(ctx, id)
	if err != nil {
		return fmt.Errorf("route %d: %w", id, err)
	}
	// The channel a route pointed at may itself be long gone — DeleteChannel
	// cascades to every route on it — but a route deleted on its own, whose
	// channel is still there, gets a message that names it; one that is not
	// gets the id instead rather than failing the delete over a lookup that
	// exists only to make the event read better.
	channelName := strconv.FormatInt(r.ChannelID, 10)
	if ch, err := org.ChannelByID(ctx, r.ChannelID); err == nil {
		channelName = ch.Name
	}
	if err := org.DeleteRoute(ctx, id); err != nil {
		return err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  channelName,
		Message:  fmt.Sprintf("route %d to channel %s removed by %s", id, channelName, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return nil
}
