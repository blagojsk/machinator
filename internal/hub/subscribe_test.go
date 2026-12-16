package hub

import (
	"testing"
	"time"
)

// drain empties ch without blocking and reports how many updates it held.
func drain(ch <-chan Update) int {
	n := 0
	for {
		select {
		case <-ch:
			n++
		default:
			return n
		}
	}
}

// TestSubscribePublishDropsOnFullBuffer covers the broker's one promise under
// load: publish never blocks, and a subscriber that cannot keep up loses the
// updates that overflow its buffer rather than stalling the caller.
func TestSubscribePublishDropsOnFullBuffer(t *testing.T) {
	tests := []struct {
		name  string
		sends int
		want  int // updates left in the channel once every send has returned
	}{
		{"under capacity: nothing is dropped", subscriberBuffer - 1, subscriberBuffer - 1},
		{"exactly at capacity: nothing is dropped", subscriberBuffer, subscriberBuffer},
		{"over capacity: the overflow is dropped", subscriberBuffer + 10, subscriberBuffer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			ch, unsubscribe := f.Subscribe(f.orgID)
			defer unsubscribe()

			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := 0; i < tt.sends; i++ {
					f.publish(f.orgID, Update{Sample: &SampleNotice{HostID: "h", HostName: "web-1", At: base}})
				}
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("publish blocked instead of dropping once the buffer filled")
			}

			if got := drain(ch); got != tt.want {
				t.Errorf("received %d updates, want %d", got, tt.want)
			}
		})
	}
}

// TestSubscribeDeliversAfterADrop covers what a resource subscriber relies on:
// a push lost to a full buffer is lost, and the next change, once the reader
// has caught up, arrives.
func TestSubscribeDeliversAfterADrop(t *testing.T) {
	f := newFixture(t)
	ch, unsubscribe := f.Subscribe(f.orgID)
	defer unsubscribe()
	for range subscriberBuffer + 5 {
		f.publish(f.orgID, Update{Sample: &SampleNotice{HostID: "h", At: base}})
	}
	if got := drain(ch); got != subscriberBuffer {
		t.Fatalf("kept %d, want the buffer's %d", got, subscriberBuffer)
	}
	f.publish(f.orgID, Update{Sample: &SampleNotice{HostID: "next", At: base}})
	select {
	case u := <-ch:
		if u.Sample == nil || u.Sample.HostID != "next" {
			t.Errorf("update = %+v, want the one published after the drop", u)
		}
	default:
		t.Error("the change after the drop was not delivered")
	}
}

// TestSubscribePerOrganization covers the tenancy rule the broker exists
// under: a subscriber in one organization never sees another's publish.
func TestSubscribePerOrganization(t *testing.T) {
	f := newFixture(t)
	other, err := f.st.AddOrganization(t.Context(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}

	mine, unsubscribeMine := f.Subscribe(f.orgID)
	defer unsubscribeMine()
	theirs, unsubscribeTheirs := f.Subscribe(other.ID)
	defer unsubscribeTheirs()

	f.publish(f.orgID, Update{Sample: &SampleNotice{HostID: "h", HostName: "web-1", At: base}})

	select {
	case u := <-mine:
		if u.Sample == nil || u.Sample.HostName != "web-1" {
			t.Fatalf("got %+v, want the sample notice this organization published", u)
		}
	case <-time.After(time.Second):
		t.Fatal("the organization's own subscriber never received the publish")
	}
	if n := drain(theirs); n != 0 {
		t.Errorf("the other organization's subscriber received %d updates, want 0", n)
	}
}

// TestUnsubscribeStopsDelivery covers the returned func: once called, a
// publish that would have reached the channel no longer does, and calling it
// again is safe.
func TestUnsubscribeStopsDelivery(t *testing.T) {
	f := newFixture(t)
	ch, unsubscribe := f.Subscribe(f.orgID)
	unsubscribe()
	unsubscribe() // idempotent: a second call must not panic

	f.publish(f.orgID, Update{Sample: &SampleNotice{HostID: "h", At: base}})
	if n := drain(ch); n != 0 {
		t.Errorf("an unsubscribed channel received %d updates, want 0", n)
	}
}
