package hub

import (
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// subscriberBuffer is how many updates a subscriber may fall behind on
// before publish drops rather than blocks. It is generous enough to absorb a
// burst -- a report that raises several events at once -- without a slow
// browser tab ever making Emit or Ingest wait on it.
const subscriberBuffer = 64

// Update is what a subscriber to [Service.Subscribe] receives: an event
// straight from the sink [Service.Emit] writes through, a sample notice for
// a report [Service.Ingest] just accepted, or one chunk of a live stream.
// Exactly one field is set.
type Update struct {
	Event  *model.Event
	Sample *SampleNotice
	Stream *StreamChunk
}

// SampleNotice says a report was accepted for a host, without repeating
// anything the report itself carried -- enough for a live page to know it
// should re-fetch its own chart, and nothing an event log entry would also
// have to account for.
type SampleNotice struct {
	HostID   string
	HostName string
	At       time.Time
}

// Subscribe opens a feed of every event and sample notice in organization
// orgID from this moment on. The channel is buffered by subscriberBuffer and
// is never closed by the service; a subscriber that falls that far behind
// misses updates rather than blocking a report or an alert, on the theory
// that a live page which missed a push still re-fetches the fragment it was
// already showing and catches up that way. The returned func removes the
// subscription and must be called exactly once, when the caller is done
// reading.
//
// Fan-out lives in this one process's memory: several hub processes behind a
// load balancer would each publish only to the subscribers that connected to
// them, never to one another's.
func (s *Service) Subscribe(orgID string) (<-chan Update, func()) {
	ch := make(chan Update, subscriberBuffer)
	s.subMu.Lock()
	s.subs[orgID] = append(s.subs[orgID], ch)
	s.subMu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() { s.unsubscribe(orgID, ch) })
	}
	return ch, unsubscribe
}

// unsubscribe removes ch from orgID's subscriber list.
func (s *Service) unsubscribe(orgID string, ch chan Update) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	subs := s.subs[orgID]
	for i, c := range subs {
		if c == ch {
			s.subs[orgID] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
	if len(s.subs[orgID]) == 0 {
		delete(s.subs, orgID)
	}
}

// publish fans u out to every subscriber in orgID. A subscriber whose buffer
// is already full drops it rather than being waited for: the caller is Emit
// or Ingest, and neither may block on a browser tab that stopped reading.
func (s *Service) publish(orgID string, u Update) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for _, ch := range s.subs[orgID] {
		select {
		case ch <- u:
		default:
		}
	}
}
