package sshmode

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"time"
)

// entryKind classifies what a path resolves to inside a memFS.
type entryKind int

const (
	kindNone entryKind = iota
	kindFile
	kindDir
	kindLink
)

// errNotDir is this package's stand-in for a missing fs.ErrNotDir: the
// standard library has no sentinel for "not a directory", so ReadDir uses
// this one, consistently, wherever a caller asks it to list a file or a
// symlink as though it were a directory.
var errNotDir = errors.New("not a directory")

// errIsDir reports that a caller tried to read a directory's bytes through
// Read. ReadDir is the only way this filesystem lets a caller see what a
// directory holds.
var errIsDir = errors.New("is a directory")

// memFS is a read-only filesystem held entirely in memory: one interval's
// worth of files gathered from a remote host, with the directories they
// imply synthesised around them. Nothing mutates after newMemFS returns, so
// a *memFS is safe for any number of concurrent readers.
type memFS struct {
	files map[string][]byte   // path -> content
	links map[string]string   // path -> symlink target
	dirs  map[string][]string // directory path -> sorted child base names; "." always present
}

var (
	_ fs.FS         = (*memFS)(nil)
	_ fs.ReadFileFS = (*memFS)(nil)
	_ fs.ReadDirFS  = (*memFS)(nil)
	_ fs.StatFS     = (*memFS)(nil)
	_ fs.ReadLinkFS = (*memFS)(nil)
)

// newMemFS builds a filesystem from files (path -> content) and links (path
// -> symlink target). Paths are io/fs names: slash-separated, relative, with
// no leading slash and no "." or ".." elements. A path neither map names is
// not there. Every directory a path implies -- each parent from the path up
// to "." -- is synthesised automatically. When a file and a link share a
// path, the file wins.
func newMemFS(files map[string][]byte, links map[string]string) *memFS {
	f := &memFS{
		files: make(map[string][]byte, len(files)),
		links: make(map[string]string, len(links)),
	}
	children := map[string]map[string]struct{}{".": {}}
	addAncestors := func(p string) {
		dir, base := path.Dir(p), path.Base(p)
		for {
			if children[dir] == nil {
				children[dir] = make(map[string]struct{})
			}
			children[dir][base] = struct{}{}
			if dir == "." {
				break
			}
			base, dir = path.Base(dir), path.Dir(dir)
		}
	}
	for p, content := range files {
		f.files[p] = content
		addAncestors(p)
	}
	for p, target := range links {
		if _, exists := f.files[p]; exists {
			continue // a file at the same path wins over a link
		}
		f.links[p] = target
		addAncestors(p)
	}
	f.dirs = make(map[string][]string, len(children))
	for dir, names := range children {
		sorted := make([]string, 0, len(names))
		for name := range names {
			sorted = append(sorted, name)
		}
		sort.Strings(sorted)
		f.dirs[dir] = sorted
	}
	return f
}

// kind reports what name names. "." always resolves to kindDir, even in an
// empty filesystem, because dirs always holds an entry for it.
func (f *memFS) kind(name string) entryKind {
	if _, ok := f.files[name]; ok {
		return kindFile
	}
	if _, ok := f.links[name]; ok {
		return kindLink
	}
	if _, ok := f.dirs[name]; ok {
		return kindDir
	}
	return kindNone
}

// fileInfo builds the FileInfo for name, whose kind the caller has already
// looked up: a name's kind decides what its Size and Mode report, and there
// is no other way to tell a file, a directory and a link apart here.
func (f *memFS) fileInfo(name string, kind entryKind) fileInfo {
	switch kind {
	case kindFile:
		return fileInfo{name: path.Base(name), size: int64(len(f.files[name]))}
	case kindLink:
		return fileInfo{name: path.Base(name), mode: fs.ModeSymlink}
	default: // kindDir
		return fileInfo{name: path.Base(name), mode: fs.ModeDir}
	}
}

// pathErr builds the *fs.PathError every method below returns on failure,
// naming op after the method the way os's own filesystem does ("open",
// "stat", and so on), so a caller's errors.Is(err, fs.ErrNotExist) or
// errors.Is(err, fs.ErrInvalid) behaves the same as it would against
// os.DirFS.
func pathErr(op, name string, err error) error {
	return &fs.PathError{Op: op, Path: name, Err: err}
}

// validate rejects any name fs.ValidPath itself would reject -- rooted,
// empty, or carrying a "." or ".." element -- the same check os.DirFS makes
// before it looks at its own tree.
func validate(op, name string) error {
	if !fs.ValidPath(name) {
		return pathErr(op, name, fs.ErrInvalid)
	}
	return nil
}

// Open implements fs.FS. It never resolves a symlink -- ReadLink is the only
// way to see one -- so opening a link's path is an error rather than a
// shortcut to its target.
func (f *memFS) Open(name string) (fs.File, error) {
	if err := validate("open", name); err != nil {
		return nil, err
	}
	switch kind := f.kind(name); kind {
	case kindFile:
		return &memFile{info: f.fileInfo(name, kind), r: bytes.NewReader(f.files[name])}, nil
	case kindDir:
		entries, err := f.ReadDir(name)
		if err != nil {
			return nil, err
		}
		return &memDir{info: f.fileInfo(name, kind), path: name, entries: entries}, nil
	case kindLink:
		return nil, pathErr("open", name, fs.ErrInvalid)
	default:
		return nil, pathErr("open", name, fs.ErrNotExist)
	}
}

// Stat implements fs.StatFS.
func (f *memFS) Stat(name string) (fs.FileInfo, error) {
	return f.stat("stat", name)
}

// Lstat implements fs.ReadLinkFS. It reports exactly what Stat does: every
// symlink here names something outside this filesystem (a "socket:[12345]"
// or a "/dev/null", never a path inside it), so there is no target within
// this filesystem for Stat to follow or for Lstat to stop short of.
func (f *memFS) Lstat(name string) (fs.FileInfo, error) {
	return f.stat("lstat", name)
}

func (f *memFS) stat(op, name string) (fs.FileInfo, error) {
	if err := validate(op, name); err != nil {
		return nil, err
	}
	kind := f.kind(name)
	if kind == kindNone {
		return nil, pathErr(op, name, fs.ErrNotExist)
	}
	return f.fileInfo(name, kind), nil
}

// ReadFile implements fs.ReadFileFS. It returns a fresh copy of the stored
// content on every call, so a caller mutating the returned slice cannot
// corrupt what the next ReadFile call -- or another goroutine's -- sees.
func (f *memFS) ReadFile(name string) ([]byte, error) {
	if err := validate("readfile", name); err != nil {
		return nil, err
	}
	content, ok := f.files[name]
	if !ok {
		switch f.kind(name) {
		case kindDir:
			return nil, pathErr("readfile", name, errIsDir)
		case kindLink:
			return nil, pathErr("readfile", name, fs.ErrInvalid)
		default:
			return nil, pathErr("readfile", name, fs.ErrNotExist)
		}
	}
	out := make([]byte, len(content))
	copy(out, content)
	return out, nil
}

// ReadDir implements fs.ReadDirFS, returning entries sorted by name -- the
// order os.ReadDir gives, which the /proc parsers rely on for a stable scan.
func (f *memFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := validate("readdir", name); err != nil {
		return nil, err
	}
	names, ok := f.dirs[name]
	if !ok {
		switch f.kind(name) {
		case kindFile, kindLink:
			return nil, pathErr("readdir", name, errNotDir)
		default:
			return nil, pathErr("readdir", name, fs.ErrNotExist)
		}
	}
	entries := make([]fs.DirEntry, len(names))
	for i, child := range names {
		childPath := path.Join(name, child)
		entries[i] = fs.FileInfoToDirEntry(f.fileInfo(childPath, f.kind(childPath)))
	}
	return entries, nil
}

// ReadLink implements fs.ReadLinkFS.
func (f *memFS) ReadLink(name string) (string, error) {
	if err := validate("readlink", name); err != nil {
		return "", err
	}
	if target, ok := f.links[name]; ok {
		return target, nil
	}
	if f.kind(name) == kindNone {
		return "", pathErr("readlink", name, fs.ErrNotExist)
	}
	return "", pathErr("readlink", name, fs.ErrInvalid) // present, but not a link
}

// fileInfo is the fs.FileInfo every name resolves to. Size is the content
// length for a file and always 0 for a directory and a link -- a link's
// target lives outside this filesystem, so there is no content of its own to
// measure. ModTime is always the zero time because nothing here carries a
// timestamp, and Mode carries only the type bit: no permission bits mean
// anything for a filesystem no one writes to.
type fileInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i fileInfo) Name() string       { return i.name }
func (i fileInfo) Size() int64        { return i.size }
func (i fileInfo) Mode() fs.FileMode  { return i.mode }
func (i fileInfo) ModTime() time.Time { return time.Time{} }
func (i fileInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fileInfo) Sys() any           { return nil }

// memFile is a regular file open for reading. Each Open call builds its own
// bytes.Reader over the same, never-mutated content slice, so two Opens of
// the same path read -- and seek -- independently of one another.
type memFile struct {
	info fileInfo
	r    *bytes.Reader
}

func (f *memFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *memFile) Read(b []byte) (int, error) { return f.r.Read(b) }
func (f *memFile) Close() error               { return nil }

// memDir is an open directory. Its entries are computed once, by ReadDir, at
// Open time, so Open(name)'s own ReadDir(-1) and memFS.ReadDir(name) always
// agree.
type memDir struct {
	info    fileInfo
	path    string
	entries []fs.DirEntry
	offset  int
}

func (d *memDir) Stat() (fs.FileInfo, error) { return d.info, nil }

func (d *memDir) Read([]byte) (int, error) {
	return 0, pathErr("read", d.path, errIsDir)
}

func (d *memDir) Close() error { return nil }

// ReadDir implements fs.ReadDirFile with os.File's own contract: n <= 0
// returns every remaining entry (nil error, even when none remain), and
// n > 0 returns up to n entries and io.EOF once none are left.
func (d *memDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		rest := d.entries[d.offset:]
		d.offset = len(d.entries)
		return rest, nil
	}
	if d.offset >= len(d.entries) {
		return nil, io.EOF
	}
	end := d.offset + n
	if end > len(d.entries) {
		end = len(d.entries)
	}
	batch := d.entries[d.offset:end]
	d.offset = end
	return batch, nil
}
