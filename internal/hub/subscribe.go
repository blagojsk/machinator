package hub

import (
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// subscriberBuffer is how many updates a subscriber may fall behind on
// before publish drops rather than blocks. It is generous enough to absorb a
// burst -- a report that raises several events at once -- without a slow
// browser tab ever making Emit or Ingest wait on it.
const subscriberBuffer = 64

// Update is what a subscriber to [Service.Subscribe] receives: an event
// straight from the sink [Service.Emit] writes through, a sample notice for
// a report [Service.Ingest] just accepted, one chunk of a live stream, or a
// work notice. Exactly one field is set.
type Update struct {
	Event  *model.Event
	Sample *SampleNotice
	Stream *StreamChunk
	Work   *WorkNotice
}

// The kinds of queued work a [WorkNotice] can name.
const (
	WorkDeployment  = "deployment"
	WorkBackup      = "backup"
	WorkRestore     = "restore"
	WorkDatabase    = "database"
	WorkCloudServer = "cloud_server"
	WorkRunbookRun  = "runbook_run"
)

// The states of a [WorkNotice] that are not a row's own status word: the one
// a runbook run reports each time it records a step.
const (
	WorkStepSucceeded = "step_succeeded"
	WorkStepFailed    = "step_failed"
)

// WorkNotice says that a queued piece of work changed state and nothing
// else: which kind of row, its id, its new state in the words the row uses,
// and whether that state is terminal. It is not an event, is never stored,
// and exists so a caller waiting on the work does not have to poll.
type WorkNotice struct {
	Kind  string
	ID    string
	State string
	Done  bool
	// Accepted is the acceptance time of the restore a WorkRestore notice ends: the since its caller was given by
	// RestoreBackup. A backup is restored again and again under one id, so this is what says whose end a notice
	// is. It is zero for every other kind.
	Accepted time.Time
}

// publishRestoreEnd tells orgID's subscribers how the restore of backup id, accepted at accepted, ended.
func (s *Service) publishRestoreEnd(orgID, id, outcome string, accepted time.Time) {
	s.publish(orgID, Update{Work: &WorkNotice{
		Kind: WorkRestore, ID: id, State: outcome, Done: true, Accepted: accepted,
	}})
}

// publishWork tells orgID's subscribers that a row changed state.
func (s *Service) publishWork(orgID, kind, id, state string, done bool) {
	s.publish(orgID, Update{Work: &WorkNotice{Kind: kind, ID: id, State: state, Done: done}})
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
