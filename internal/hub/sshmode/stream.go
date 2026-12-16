package sshmode

import (
	"context"
	"io"
)

// hubSink is the [agent.StreamOpener] an SSH host's commands write through.
// An agent opens a chunked request back to the hub; here the hub is already
// the one running the follow, so a chunk goes straight into its broker with
// no HTTP hop at all — and the two ends behave the same either way, because
// a write fails the moment the stream is over.
type hubSink struct {
	fleet Fleet
}

// Open returns the writer one stream's output goes into. Nothing is
// allocated on the far side: the stream already exists, opened by whoever
// queued the command.
func (s *hubSink) Open(_ context.Context, streamID string) (io.WriteCloser, error) {
	return &hubSinkWriter{fleet: s.fleet, streamID: streamID}, nil
}

// hubSinkWriter writes one stream's chunks into the hub's broker.
type hubSinkWriter struct {
	fleet    Fleet
	streamID string
}

// Write publishes p to whoever is watching, and fails once the stream has
// ended — which is what stops the follow producing it.
func (w *hubSinkWriter) Write(p []byte) (int, error) {
	if err := w.fleet.WriteStream(w.streamID, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close ends the stream, saying what ended it, exactly as the agent closing
// its request body does.
func (w *hubSinkWriter) Close() error {
	w.fleet.EndStream(w.streamID, "the host stopped streaming")
	return nil
}
