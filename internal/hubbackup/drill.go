package hubbackup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// drillCleanupTimeout bounds the final drop of the scratch database, which runs even when the drill was cancelled.
const drillCleanupTimeout = 5 * time.Minute

// Drill restores the newest dump into the scratch database machinator_drill, counts its tables and drops the
// database again, whatever happened. It never writes to the hub's database and never to disk.
func (c *Commands) Drill(ctx context.Context) error {
	s, err := c.begin()
	if err != nil {
		return err
	}
	newest, keys, err := c.newestDump(ctx)
	if err != nil {
		return err
	}
	if age := c.Now().Sub(newest.stamp); age > c.Config.MaxAgeFor() {
		return fmt.Errorf("the newest dump, %s, is %s old, older than %s: the backup is not running",
			newest.key, age.Round(time.Minute), c.Config.MaxAgeFor())
	}
	for _, p := range c.Config.FileList() {
		if k := fileKey(newest.key, filepath.Base(p)); !keys[k] {
			return fmt.Errorf("the newest dump has no object %s: its files were not uploaded", k)
		}
	}

	if err := c.run(ctx, nil, nil, c.Config.DropdbArgv()); err != nil {
		return err
	}
	n, err := s.restoreAndCount(ctx, newest.key)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), drillCleanupTimeout)
	defer cancel()
	if derr := c.run(cleanup, nil, nil, c.Config.DropdbArgv()); derr != nil && err == nil {
		err = derr
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Stdout, "hub restore-drill: %s restored with %d tables\n", newest.key, n)
	return nil
}

// restoreAndCount restores the dump into a fresh scratch database and counts its tables.
func (s *session) restoreAndCount(ctx context.Context, key string) (int, error) {
	if err := s.run(ctx, nil, nil, s.Config.CreatedbArgv()); err != nil {
		return 0, err
	}
	if err := s.restoreScratch(ctx, key); err != nil {
		return 0, err
	}
	var count bytes.Buffer
	if err := s.run(ctx, nil, &count, s.Config.CountArgv()); err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(count.String()))
	if err != nil {
		return 0, fmt.Errorf("the table count %q is not a number", strings.TrimSpace(count.String()))
	}
	if n == 0 {
		return 0, fmt.Errorf("%s restored with no table", key)
	}
	return n, nil
}

func (s *session) restoreScratch(ctx context.Context, key string) error {
	body, err := s.Client.Get(ctx, s.Config.Storage(), key)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", key, err)
	}
	defer body.Close()
	dec := &trackedReader{r: NewDecrypter(body, s.pass)}
	if err := s.run(ctx, dec, nil, s.Config.RestoreArgv()); err != nil {
		if dec.err != nil {
			return fmt.Errorf("%s does not decrypt: %w", key, dec.err)
		}
		return fmt.Errorf("restore %s: %w", key, err)
	}
	if _, err := io.Copy(io.Discard, dec); err != nil {
		return fmt.Errorf("%s does not decrypt: %w", key, err)
	}
	return nil
}
