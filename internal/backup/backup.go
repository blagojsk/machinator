// Package backup writes to, reads from and lists an S3-compatible bucket, with the digests an upload carries, and names
// the [Runner] the dump and restore programs of `hub backup` run through.
package backup

import (
	"context"
	"io"
)

// Runner runs a program on this host with its streams wired up: standard
// input from in, standard output to out, and standard error returned. Either
// stream may be nil, which discards it.
//
// It is a wider seam than collect.Runner's combined output on purpose: a dump
// is gigabytes on standard output that must never be held in memory, and the
// two streams have to stay apart so a warning on standard error is not
// spliced into the middle of a dump. collect.ExecRunner satisfies both.
type Runner interface {
	RunStream(ctx context.Context, in io.Reader, out io.Writer, name string, args ...string) ([]byte, error)
}
