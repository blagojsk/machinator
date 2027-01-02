package hub

import (
	"context"
	"testing"
	"time"
)

// collectWork reads ch until n work notices have arrived, ignoring every
// other kind of update.
func collectWork(t *testing.T, ch <-chan Update, n int) []WorkNotice {
	t.Helper()
	var got []WorkNotice
	timeout := time.After(15 * time.Second)
	for len(got) < n {
		select {
		case u := <-ch:
			if u.Work != nil {
				got = append(got, *u.Work)
			}
		case <-timeout:
			t.Fatalf("timed out after %d of %d work notices: %+v", len(got), n, got)
		}
	}
	return got
}

// moreWork reports every work notice still waiting on ch.
func moreWork(ch <-chan Update) []WorkNotice {
	var out []WorkNotice
	for {
		select {
		case u := <-ch:
			if u.Work != nil {
				out = append(out, *u.Work)
			}
		default:
			return out
		}
	}
}

func TestWorkNoticeStaysInItsOrganization(t *testing.T) {
	kinds := []string{WorkDeployment, WorkBackup, WorkRestore, WorkDatabase, WorkCloudServer, WorkRunbookRun}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			other, err := f.st.AddOrganization(context.Background(), "other")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			mine, release := f.Subscribe(f.orgID)
			defer release()
			theirs, releaseTheirs := f.Subscribe(other.ID)
			defer releaseTheirs()

			f.publishWork(f.orgID, kind, "abc", "running", false)

			got := collectWork(t, mine, 1)
			want := WorkNotice{Kind: kind, ID: "abc", State: "running"}
			if got[0] != want {
				t.Errorf("notice = %+v, want %+v", got[0], want)
			}
			if n := moreWork(theirs); len(n) != 0 {
				t.Errorf("the other organization received %+v", n)
			}
		})
	}
}
