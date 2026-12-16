package hub

import "time"

// finishedRemovalWindow is how long a finished removal is remembered. A destroy's host has answered before its next
// report, and a preview's finish waits for a snapshot without its containers, so the report that drops the container
// lands well inside the window; only a report already in flight at the finish can still ask about it.
const finishedRemovalWindow = 10 * time.Minute

// finishedKind says what a finished removal removed, so a database and a preview never share a key.
type finishedKind string

const (
	finishedPreview  finishedKind = "preview"
	finishedDatabase finishedKind = "database"
)

// finishedKey names what the hub finished removing from one host of one organization: a preview's application id or
// a database's id.
type finishedKey struct {
	kind               finishedKind
	org, host, subject string
}

// recordFinishedRemoval remembers a finished removal and drops the ones past the window. The caller holds removalEndMu.
func (s *Service) recordFinishedRemoval(key finishedKey) {
	now := s.now()
	for k, at := range s.finishedRemovals {
		if now.Sub(at) >= finishedRemovalWindow {
			delete(s.finishedRemovals, k)
		}
	}
	s.finishedRemovals[key] = now
}

// removedWithinWindow reports whether the hub finished that removal within the window. The caller holds removalEndMu.
func (s *Service) removedWithinWindow(key finishedKey) bool {
	at, ok := s.finishedRemovals[key]
	return ok && s.now().Sub(at) < finishedRemovalWindow
}
