package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
	"github.com/fsnotify/fsnotify"
)

const (
	defaultPollEvery = 2 * time.Second // safety net when inotify misses something
	defaultTailBuf   = 256
	readChunk        = 32 * 1024
	maxLine          = 64 * 1024
	maxChunksPerPoll = 64 // never hog the goroutine on a huge backlog
)

// Tailer follows files like `tail -F`: from the end, across rotation and
// truncation. One goroutine and one directory watch per file path, no matter
// how many subscribers.
type Tailer struct {
	clk       module.Clock
	pollEvery time.Duration

	mu    sync.Mutex
	w     *fsnotify.Watcher
	tails map[string]*tail
	dirs  map[string]int // watched directory -> refcount
	done  chan struct{}
}

// NewTailer creates a tailer. Call Close when finished.
func NewTailer(clk module.Clock) *Tailer {
	if clk == nil {
		clk = RealClock{}
	}
	return &Tailer{clk: clk, pollEvery: defaultPollEvery, tails: map[string]*tail{}, dirs: map[string]int{}}
}

type sub struct{ ch chan module.Line }

type tail struct {
	t    *Tailer
	path string
	kick chan struct{}
	stop chan struct{}

	subMu sync.Mutex
	subs  map[*sub]struct{}

	// owned by the tail goroutine
	f       *os.File
	offset  int64
	partial []byte
}

// Tail subscribes to lines appended to path. If the file does not exist yet it
// is picked up when it appears. Permission errors are returned immediately so
// the caller can surface a hint. The channel closes when ctx is done.
func (tr *Tailer) Tail(ctx context.Context, path string, opts module.TailOptions) (<-chan module.Line, error) {
	path = filepath.Clean(path)
	bufSize := opts.Buffer
	if bufSize <= 0 {
		bufSize = defaultTailBuf
	}
	s := &sub{ch: make(chan module.Line, bufSize)}

	tr.mu.Lock()
	t, ok := tr.tails[path]
	if !ok {
		var err error
		if t, err = tr.newTail(path, opts.FromStart); err != nil {
			tr.mu.Unlock()
			return nil, err
		}
		tr.tails[path] = t
	}
	t.subMu.Lock()
	t.subs[s] = struct{}{}
	t.subMu.Unlock()
	tr.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
		case <-tr.doneCh():
		}
		tr.unsubscribe(t, s)
	}()
	return s.ch, nil
}

func (tr *Tailer) doneCh() <-chan struct{} {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.done == nil {
		tr.done = make(chan struct{})
	}
	return tr.done
}

// newTail must be called with tr.mu held.
func (tr *Tailer) newTail(path string, fromStart bool) (*tail, error) {
	t := &tail{t: tr, path: path, kick: make(chan struct{}, 1), stop: make(chan struct{}), subs: map[*sub]struct{}{}}
	if err := t.open(!fromStart); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := tr.watchDir(filepath.Dir(path)); err != nil {
		if t.f != nil {
			t.f.Close()
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
		// other errors (inotify limit reached): fall back to polling only
	}
	go t.run()
	return t, nil
}

// watchDir must be called with tr.mu held.
func (tr *Tailer) watchDir(dir string) error {
	if tr.dirs[dir] > 0 {
		tr.dirs[dir]++
		return nil
	}
	if tr.w == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			return err
		}
		tr.w = w
		go tr.dispatch(w)
	}
	if err := tr.w.Add(dir); err != nil {
		return err
	}
	tr.dirs[dir] = 1
	return nil
}

// unwatchDir must be called with tr.mu held.
func (tr *Tailer) unwatchDir(dir string) {
	if tr.dirs[dir] == 0 {
		return
	}
	if tr.dirs[dir]--; tr.dirs[dir] == 0 {
		delete(tr.dirs, dir)
		_ = tr.w.Remove(dir)
	}
}

// dispatch routes inotify events to the tail of the matching path.
func (tr *Tailer) dispatch(w *fsnotify.Watcher) {
	for {
		select {
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			tr.mu.Lock()
			t := tr.tails[filepath.Clean(ev.Name)]
			tr.mu.Unlock()
			if t != nil {
				select {
				case t.kick <- struct{}{}:
				default:
				}
			}
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
		}
	}
}

func (tr *Tailer) unsubscribe(t *tail, s *sub) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	t.subMu.Lock()
	if _, ok := t.subs[s]; !ok {
		t.subMu.Unlock()
		return
	}
	delete(t.subs, s)
	close(s.ch)
	empty := len(t.subs) == 0
	t.subMu.Unlock()
	if empty {
		delete(tr.tails, t.path)
		close(t.stop)
		tr.unwatchDir(filepath.Dir(t.path))
	}
}

// Close stops all tails and the watcher.
func (tr *Tailer) Close() error {
	tr.mu.Lock()
	if tr.done == nil {
		tr.done = make(chan struct{})
	}
	select {
	case <-tr.done:
	default:
		close(tr.done)
	}
	w := tr.w
	tr.mu.Unlock()
	if w != nil {
		return w.Close()
	}
	return nil
}

// ---- per-file goroutine ----

func (t *tail) run() {
	defer func() {
		if t.f != nil {
			t.f.Close()
		}
	}()
	ticker := time.NewTicker(t.t.pollEvery)
	defer ticker.Stop()
	t.poll() // picks up a pre-existing backlog when started with FromStart
	for {
		select {
		case <-t.kick:
		case <-ticker.C:
		case <-t.stop:
			return
		}
		t.poll()
	}
}

// open opens the path; fromEnd positions at the current end of the file.
func (t *tail) open(fromEnd bool) error {
	f, err := os.Open(t.path)
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err == nil && !st.Mode().IsRegular() {
		f.Close()
		return ErrNotRegular
	}
	var off int64
	if fromEnd {
		if off, err = f.Seek(0, io.SeekEnd); err != nil {
			f.Close()
			return err
		}
	}
	t.f, t.offset, t.partial = f, off, nil
	return nil
}

func (t *tail) poll() {
	if t.f == nil {
		if t.open(false) != nil { // a file that appears later is read from its start
			return
		}
		t.readAvailable()
		return
	}
	cur, err := t.f.Stat()
	if err != nil {
		return
	}
	onDisk, perr := os.Stat(t.path)
	switch {
	case perr == nil && !os.SameFile(cur, onDisk):
		// Rotated: drain what is left in the old file, then follow the new one.
		t.readAvailable()
		t.f.Close()
		t.f = nil
		if t.open(false) == nil {
			t.readAvailable()
		}
	case perr == nil && onDisk.Size() < t.offset:
		// Truncated in place.
		if _, err := t.f.Seek(0, io.SeekStart); err == nil {
			t.offset, t.partial = 0, nil
		}
		t.readAvailable()
	default:
		// Includes "path removed but old handle still readable": keep draining
		// until the new file shows up.
		t.readAvailable()
	}
}

func (t *tail) readAvailable() {
	buf := make([]byte, readChunk)
	for range maxChunksPerPoll {
		n, err := t.f.Read(buf)
		if n > 0 {
			t.offset += int64(n)
			t.consume(buf[:n])
		}
		if err != nil || n == 0 {
			return
		}
	}
	select { // backlog remains: come back soon
	case t.kick <- struct{}{}:
	default:
	}
}

func (t *tail) consume(b []byte) {
	t.partial = append(t.partial, b...)
	for {
		i := bytes.IndexByte(t.partial, '\n')
		if i < 0 {
			break
		}
		t.emit(t.partial[:i])
		t.partial = t.partial[i+1:]
	}
	if len(t.partial) > maxLine { // pathological line without newline
		t.emit(t.partial[:maxLine])
		t.partial = t.partial[:0]
	}
	if len(t.partial) == 0 {
		t.partial = nil // release the backing array of big chunks
	}
}

func (t *tail) emit(line []byte) {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if len(line) == 0 {
		return
	}
	l := module.Line{Path: t.path, Text: string(line), Time: t.t.clk.Now()}
	t.subMu.Lock()
	defer t.subMu.Unlock()
	for s := range t.subs {
		select {
		case s.ch <- l:
		default: // slow reader: drop rather than block everyone
		}
	}
}
