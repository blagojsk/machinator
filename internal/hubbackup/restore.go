package hubbackup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

const (
	dumpSuffix = ".dump.enc"
	dumpMagic  = "PGDMP"
	// maxFileObject bounds what a named file's object may decrypt to in memory: the file limit and its padding.
	maxFileObject = maxFileSize + 64
)

// dump is one dump object found under the prefix.
type dump struct {
	key   string
	stamp time.Time
}

// newestDump is the dump with the latest stamp under the prefix, and every key listed.
func (c *Commands) newestDump(ctx context.Context) (dump, map[string]bool, error) {
	objects, err := c.Client.List(ctx, c.Config.Storage(), c.Config.Prefix)
	if err != nil {
		return dump{}, nil, fmt.Errorf("list %s: %w", c.Config.Prefix, err)
	}
	own := ownKey(c.Config.Prefix)
	keys := map[string]bool{}
	var dumps []dump
	for _, o := range objects {
		keys[o.Key] = true
		m := own.FindStringSubmatch(o.Key)
		if m == nil || !strings.HasSuffix(o.Key, dumpSuffix) || strings.Contains(o.Key, ".file-") {
			continue
		}
		stamp, err := time.Parse(stampLayout, m[1])
		if err != nil {
			continue
		}
		dumps = append(dumps, dump{key: o.Key, stamp: stamp})
	}
	if len(dumps) == 0 {
		return dump{}, nil, fmt.Errorf("there is no dump under %s", c.Config.Prefix)
	}
	sort.Slice(dumps, func(i, j int) bool {
		if !dumps[i].stamp.Equal(dumps[j].stamp) {
			return dumps[i].stamp.After(dumps[j].stamp)
		}
		return dumps[i].key > dumps[j].key
	})
	return dumps[0], keys, nil
}

// fileKey is the object of a named file that was uploaded beside a dump.
func fileKey(dumpKey, name string) string {
	return strings.TrimSuffix(dumpKey, dumpSuffix) + ".file-" + name + ".enc"
}

// Restore writes one dump, or with file set the named file of the same stamp, to out, decrypted. It writes nothing
// to out unless the data has begun as it should, and never runs a program.
func (c *Commands) Restore(ctx context.Context, key, file string, out io.Writer) error {
	s, err := c.begin()
	if err != nil {
		return err
	}
	if key != "" && !strings.HasPrefix(key, c.Config.Prefix) {
		return fmt.Errorf("%s is outside the prefix %s", key, c.Config.Prefix)
	}
	if file != "" && (!baseName.MatchString(file) || strings.Contains(file, "..") || strings.HasSuffix(file, ".")) {
		return fmt.Errorf("%q is not the base name of a backed up file", file)
	}
	if key == "" {
		d, _, err := c.newestDump(ctx)
		if err != nil {
			return err
		}
		key = d.key
		fmt.Fprintf(c.Stderr, "hub restore: %s\n", key)
	}
	if !strings.HasSuffix(key, dumpSuffix) {
		return fmt.Errorf("%s is not a dump", key)
	}
	if file != "" {
		return s.restoreFile(ctx, fileKey(key, file), out)
	}
	body, err := c.Client.Get(ctx, c.Config.Storage(), key)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", key, err)
	}
	defer body.Close()
	dec := NewDecrypter(body, s.pass)
	head := make([]byte, len(dumpMagic))
	if _, err := io.ReadFull(dec, head); err != nil || !bytes.Equal(head, []byte(dumpMagic)) {
		return fmt.Errorf("%s does not decrypt to a dump: wrong passphrase, or a damaged object", key)
	}
	if _, err := out.Write(head); err != nil {
		return err
	}
	if _, err := io.Copy(out, dec); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// restoreFile writes a named file once the whole object has decrypted and its padding has checked.
func (s *session) restoreFile(ctx context.Context, key string, out io.Writer) error {
	body, err := s.Client.Get(ctx, s.Config.Storage(), key)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", key, err)
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(NewDecrypter(body, s.pass), maxFileObject+1))
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if len(data) > maxFileObject {
		return fmt.Errorf("%s is larger than a backed up file can be", key)
	}
	_, err = out.Write(data)
	return err
}
