package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func newTestTailer(t *testing.T) *Tailer {
	tr := NewTailer(nil)
	tr.pollEvery = 50 * time.Millisecond
	t.Cleanup(func() { tr.Close() })
	return tr
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, ch <-chan module.Line, want string) {
	t.Helper()
	select {
	case l, ok := <-ch:
		if !ok {
			t.Fatalf("channel closed, wanted %q", want)
		}
		if l.Text != want {
			t.Fatalf("got %q want %q", l.Text, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for %q", want)
	}
}

func expectNone(t *testing.T, ch <-chan module.Line) {
	t.Helper()
	select {
	case l := <-ch:
		t.Fatalf("unexpected line %q", l.Text)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTailFollowsFromEnd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	appendFile(t, p, "old line\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := newTestTailer(t).Tail(ctx, p, module.TailOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expectNone(t, ch) // existing content is not replayed
	appendFile(t, p, "one\ntwo\npart")
	expect(t, ch, "one")
	expect(t, ch, "two")
	expectNone(t, ch) // partial line is held back
	appendFile(t, p, "ial\r\n")
	expect(t, ch, "partial")
}

func TestTailFromStart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	appendFile(t, p, "first\nsecond\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := newTestTailer(t).Tail(ctx, p, module.TailOptions{FromStart: true})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, ch, "first")
	expect(t, ch, "second")
}

func TestTailRotation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.log")
	appendFile(t, p, "x\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _ := newTestTailer(t).Tail(ctx, p, module.TailOptions{})
	appendFile(t, p, "before\n")
	expect(t, ch, "before")
	appendFile(t, p, "last-in-old\n")
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	appendFile(t, p, "in-new\n")
	expect(t, ch, "last-in-old")
	expect(t, ch, "in-new")
	appendFile(t, p, "again\n")
	expect(t, ch, "again")
}

func TestTailTruncation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	appendFile(t, p, "aaaaaaaaaaaaaaaa\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _ := newTestTailer(t).Tail(ctx, p, module.TailOptions{})
	appendFile(t, p, "bbbbbbbbbbbbbbbb\n")
	expect(t, ch, "bbbbbbbbbbbbbbbb")
	if err := os.Truncate(p, 0); err != nil {
		t.Fatal(err)
	}
	appendFile(t, p, "short\n")
	expect(t, ch, "short")
}

func TestTailFileAppearsLater(t *testing.T) {
	p := filepath.Join(t.TempDir(), "later.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := newTestTailer(t).Tail(ctx, p, module.TailOptions{})
	if err != nil {
		t.Fatal(err)
	}
	appendFile(t, p, "hello\n")
	expect(t, ch, "hello")
}

func TestTailFanOutSharesOneTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	appendFile(t, p, "x\n")
	tr := newTestTailer(t)
	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	c1, _ := tr.Tail(ctx1, p, module.TailOptions{})
	c2, _ := tr.Tail(ctx2, p, module.TailOptions{})
	tr.mu.Lock()
	n := len(tr.tails)
	tr.mu.Unlock()
	if n != 1 {
		t.Fatalf("tails = %d, want 1", n)
	}
	appendFile(t, p, "shared\n")
	expect(t, c1, "shared")
	expect(t, c2, "shared")

	cancel1() // first subscriber leaves, the second keeps working
	select {
	case _, ok := <-c1:
		if ok {
			t.Fatal("expected closed channel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("c1 not closed")
	}
	appendFile(t, p, "still\n")
	expect(t, c2, "still")

	cancel2()
	deadline := time.Now().Add(2 * time.Second)
	for {
		tr.mu.Lock()
		n, d := len(tr.tails), len(tr.dirs)
		tr.mu.Unlock()
		if n == 0 && d == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tail not released: tails=%d dirs=%d", n, d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTailErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := newTestTailer(t)
	if _, err := tr.Tail(ctx, "/nonexistent-dir-xyz/a.log", module.TailOptions{}); err == nil {
		t.Error("missing directory must be an error")
	}
	if os.Geteuid() != 0 {
		p := filepath.Join(t.TempDir(), "secret.log")
		appendFile(t, p, "x\n")
		os.Chmod(p, 0)
		if _, err := tr.Tail(ctx, p, module.TailOptions{}); !os.IsPermission(err) {
			t.Errorf("want permission error, got %v", err)
		}
	}
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	appendFile(t, p, "x\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := newTestTailer(t)
	slow, _ := tr.Tail(ctx, p, module.TailOptions{Buffer: 1})
	fast, _ := tr.Tail(ctx, p, module.TailOptions{Buffer: 1000})
	var data []byte
	for i := 0; i < 500; i++ {
		data = append(data, "line\n"...)
	}
	appendFile(t, p, string(data))
	for i := 0; i < 500; i++ {
		expect(t, fast, "line")
	}
	if len(slow) > 1 {
		t.Errorf("slow buffer overfilled: %d", len(slow))
	}
}

func TestTailRefusesNonRegularFile(t *testing.T) {
	tr := NewTailer(&FakeClock{T: time.Now()})
	defer tr.Close()
	_, err := tr.Tail(context.Background(), "/dev/null", module.TailOptions{})
	if !errors.Is(err, ErrNotRegular) {
		t.Errorf("err = %v", err)
	}
}
