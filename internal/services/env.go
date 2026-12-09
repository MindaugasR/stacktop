package services

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// OSEnv is the real module.DetectEnv. Root lets tests (and chroot-style
// inspection) prefix every absolute path; ProcRoot is where /proc lives.
type OSEnv struct {
	Root     string // "" means the real filesystem
	ProcRoot string // default "/proc"
}

var _ module.DetectEnv = OSEnv{}

func (e OSEnv) p(abs string) string {
	if e.Root == "" {
		return abs
	}
	return filepath.Join(e.Root, abs)
}

// ReadFile implements module.DetectEnv.
func (e OSEnv) ReadFile(p string) ([]byte, error) { return os.ReadFile(e.p(p)) }

// Stat implements module.DetectEnv.
func (e OSEnv) Stat(p string) (fs.FileInfo, error) { return os.Stat(e.p(p)) }

// Glob implements module.DetectEnv. Matches are returned without Root.
func (e OSEnv) Glob(pattern string) ([]string, error) {
	m, err := filepath.Glob(e.p(pattern))
	if err != nil || e.Root == "" {
		return m, err
	}
	for i := range m {
		m[i] = strings.TrimPrefix(m[i], filepath.Clean(e.Root))
	}
	return m, nil
}

// Processes implements module.DetectEnv by reading /proc/*/comm.
func (e OSEnv) Processes() []string {
	root := e.ProcRoot
	if root == "" {
		root = "/proc"
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, ent := range ents {
		n := ent.Name()
		if n == "" || n[0] < '0' || n[0] > '9' {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, n, "comm"))
		if err != nil {
			continue
		}
		out = append(out, strings.TrimSpace(string(b)))
	}
	return out
}

// Getenv implements module.DetectEnv.
func (OSEnv) Getenv(k string) string { return os.Getenv(k) }

// FakeEnv is an in-memory module.DetectEnv for detector tests.
type FakeEnv struct {
	Files map[string]string // absolute path -> content; directories are implicit
	Procs []string
	Vars  map[string]string
}

var _ module.DetectEnv = FakeEnv{}

// ReadFile implements module.DetectEnv.
func (f FakeEnv) ReadFile(p string) ([]byte, error) {
	if s, ok := f.Files[p]; ok {
		return []byte(s), nil
	}
	return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
}

// Stat implements module.DetectEnv.
func (f FakeEnv) Stat(p string) (fs.FileInfo, error) {
	if s, ok := f.Files[p]; ok {
		return fakeInfo{name: path.Base(p), size: int64(len(s))}, nil
	}
	prefix := strings.TrimSuffix(p, "/") + "/"
	for k := range f.Files {
		if strings.HasPrefix(k, prefix) {
			return fakeInfo{name: path.Base(p), dir: true}, nil
		}
	}
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}

// Glob implements module.DetectEnv.
func (f FakeEnv) Glob(pattern string) ([]string, error) {
	var out []string
	for k := range f.Files {
		ok, err := path.Match(pattern, k)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Processes implements module.DetectEnv.
func (f FakeEnv) Processes() []string { return f.Procs }

// Getenv implements module.DetectEnv.
func (f FakeEnv) Getenv(k string) string { return f.Vars[k] }

type fakeInfo struct {
	name string
	size int64
	dir  bool
}

func (i fakeInfo) Name() string { return i.name }
func (i fakeInfo) Size() int64  { return i.size }
func (i fakeInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool      { return i.dir }
func (fakeInfo) Sys() any           { return nil }
