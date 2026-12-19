package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeProc is a child that runs until the test ends it.
type fakeProc struct {
	id      string
	signals []os.Signal
	killed  bool
	exited  func(error)
}

func (p *fakeProc) Signal(s os.Signal) error { p.signals = append(p.signals, s); return nil }
func (p *fakeProc) Kill() error              { p.killed = true; return nil }

type fakeStarter struct {
	// mu is for the tests that call run, where starts happen on its goroutine.
	mu     sync.Mutex
	procs  []*fakeProc
	starts []string
	fail   map[string]bool
}

func (f *fakeStarter) start(id string, exited func(error)) (proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, id)
	if f.fail[id] {
		return nil, errors.New("no binary")
	}
	p := &fakeProc{id: id, exited: exited}
	f.procs = append(f.procs, p)
	return p, nil
}

func (f *fakeStarter) last(id string) *fakeProc {
	for i := len(f.procs) - 1; i >= 0; i-- {
		if f.procs[i].id == id {
			return f.procs[i]
		}
	}
	return nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)} }
func (s *supervisor) drain()         { s.drainN(len(s.exits)) }
func (s *supervisor) drainN(n int) {
	for range n {
		e := <-s.exits
		s.exited(e.id, e.err)
	}
}

func newTestSupervisor() (*supervisor, *fakeStarter, *clock, *[]string) {
	f := &fakeStarter{fail: map[string]bool{}}
	c := newClock()
	var lines []string
	s := newSupervisor(f.start, c.now, func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) })
	return s, f, c, &lines
}

func TestSupervisorStartsAndStopsWithTheFile(t *testing.T) {
	s, f, c, _ := newTestSupervisor()
	s.reconcile([]string{"shop", "office"})
	slices.Sort(f.starts)
	if !reflect.DeepEqual(f.starts, []string{"office", "shop"}) {
		t.Fatalf("starts = %v", f.starts)
	}
	// Reading the same file again starts nothing new.
	s.reconcile([]string{"shop", "office"})
	if len(f.starts) != 2 {
		t.Fatalf("started twice: %v", f.starts)
	}

	// office leaves the file: SIGTERM once, gone when it exits.
	office := f.last("office")
	s.reconcile([]string{"shop"})
	s.reconcile([]string{"shop"})
	if !reflect.DeepEqual(office.signals, []os.Signal{syscall.SIGTERM}) {
		t.Fatalf("signals = %v", office.signals)
	}
	c.add(StopGrace - time.Second)
	s.tick()
	if office.killed {
		t.Fatal("killed inside the grace period")
	}
	office.exited(nil)
	s.drain()
	if _, ok := s.children["office"]; ok {
		t.Fatal("office still tracked")
	}
	c.add(time.Hour)
	s.tick()
	if len(f.starts) != 2 {
		t.Fatalf("a removed account started again: %v", f.starts)
	}
}

func TestSupervisorKillsAfterTheGrace(t *testing.T) {
	s, f, c, _ := newTestSupervisor()
	s.reconcile([]string{"shop"})
	s.reconcile(nil)
	c.add(StopGrace)
	s.tick()
	p := f.last("shop")
	if !p.killed {
		t.Fatal("not killed after the grace period")
	}
	p.exited(errors.New("signal: killed"))
	s.drain()
	if s.running() != 0 || len(s.children) != 0 {
		t.Fatalf("children = %v", s.children)
	}
}

func TestSupervisorRestartsWithBackoff(t *testing.T) {
	s, f, c, lines := newTestSupervisor()
	s.reconcile([]string{"shop"})
	// Each quick death doubles the wait: 1 s, 2 s, 4 s ...
	for i, wait := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second} {
		f.last("shop").exited(errors.New("exit status 1"))
		s.drain()
		n := len(f.starts)
		c.add(wait - time.Millisecond)
		s.tick()
		if len(f.starts) != n {
			t.Fatalf("death %d: restarted before %s", i+1, wait)
		}
		c.add(time.Millisecond)
		s.tick()
		if len(f.starts) != n+1 {
			t.Fatalf("death %d: not restarted after %s", i+1, wait)
		}
	}
	if !slices.ContainsFunc(*lines, func(l string) bool { return strings.Contains(l, "shop: exited: exit status 1") }) {
		t.Errorf("logs %v", *lines)
	}
	// The wait stops growing at a minute.
	for range 10 {
		f.last("shop").exited(errors.New("exit status 1"))
		s.drain()
		c.add(MaxBackoff)
		s.tick()
	}
	if got := s.children["shop"]; got.p == nil {
		t.Fatal("not running after the capped wait")
	}
	// A child that ran a while starts over at 1 s.
	c.add(healthyRun)
	f.last("shop").exited(errors.New("exit status 1"))
	s.drain()
	if d := s.children["shop"].retryAt.Sub(c.now()); d != time.Second {
		t.Fatalf("after a healthy run the wait is %s", d)
	}
}

func TestSupervisorRetriesAFailedStart(t *testing.T) {
	s, f, c, _ := newTestSupervisor()
	f.fail["shop"] = true
	s.reconcile([]string{"shop"})
	if s.running() != 0 {
		t.Fatal("running")
	}
	f.fail["shop"] = false
	c.add(time.Second)
	s.tick()
	if s.running() != 1 {
		t.Fatal("not started on the retry")
	}
}

// Removed and added back while the old child stops: the new one waits for
// the old one, so two sockets never share one pairing.
func TestSupervisorNeverRunsTwoOfOneAccount(t *testing.T) {
	s, f, c, _ := newTestSupervisor()
	s.reconcile([]string{"shop"})
	old := f.last("shop")
	s.reconcile(nil)
	s.reconcile([]string{"shop"})
	c.add(time.Minute)
	s.tick()
	if len(f.starts) != 1 {
		t.Fatalf("started while the old one ran: %v", f.starts)
	}
	old.exited(nil)
	s.drain()
	s.tick()
	if len(f.starts) != 2 || f.last("shop") == old {
		t.Fatalf("not started again: %v", f.starts)
	}
}

func TestSupervisorRunStopsEveryChild(t *testing.T) {
	s, f, _, _ := newTestSupervisor()
	s.now = time.Now
	load := func() (map[string]string, error) { return map[string]string{"shop": "", "office": ""}, nil }
	// Exit as soon as told, like a real child after SIGTERM.
	s.start = func(id string, exited func(error)) (proc, error) {
		p, err := f.start(id, exited)
		return &exitOnSignal{p.(*fakeProc)}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.run(ctx, load, time.Millisecond, time.Millisecond); close(done) }()
	deadline := time.After(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.starts)
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("children never started")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run didn't return")
	}
	for _, p := range f.procs {
		if len(p.signals) == 0 || p.signals[0] != syscall.SIGTERM {
			t.Errorf("%s got %v", p.id, p.signals)
		}
	}
}

type exitOnSignal struct{ *fakeProc }

func (p *exitOnSignal) Signal(s os.Signal) error {
	p.fakeProc.Signal(s)
	go p.exited(nil)
	return nil
}

func TestSupervisorKeepsChildrenOnABadFile(t *testing.T) {
	s, f, _, lines := newTestSupervisor()
	s.now = time.Now
	calls := 0
	load := func() (map[string]string, error) {
		calls++
		if calls == 1 {
			return map[string]string{"shop": ""}, nil
		}
		return nil, errors.New("accounts: bad json")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	s.start = func(id string, exited func(error)) (proc, error) {
		p, err := f.start(id, exited)
		return &exitOnSignal{p.(*fakeProc)}, err
	}
	s.run(ctx, load, time.Millisecond, time.Millisecond)
	if calls < 2 {
		t.Fatal("never reloaded")
	}
	if p := f.last("shop"); p == nil || len(p.signals) != 1 {
		t.Fatalf("shop was stopped before shutdown: %+v", p)
	}
	if !slices.ContainsFunc(*lines, func(l string) bool { return strings.Contains(l, "bad json") }) {
		t.Errorf("logs %v", *lines)
	}
}

// A changed account starts again; an unchanged one keeps running.
func TestSupervisorRestartsAChangedAccount(t *testing.T) {
	s, f, _, lines := newTestSupervisor()
	s.reconcileVersions(map[string]string{"shop": "v1", "office": "v1"})
	shop := f.last("shop")
	s.reconcileVersions(map[string]string{"shop": "v2", "office": "v1"})
	if len(shop.signals) != 1 || shop.signals[0] != syscall.SIGTERM {
		t.Fatalf("shop got %v", shop.signals)
	}
	if p := f.last("office"); len(p.signals) != 0 {
		t.Fatalf("office got %v", p.signals)
	}
	// Changed again while it stops: still one SIGTERM.
	s.reconcileVersions(map[string]string{"shop": "v3", "office": "v1"})
	if len(shop.signals) != 1 {
		t.Fatalf("shop got %v", shop.signals)
	}
	shop.exited(nil)
	s.drain()
	s.tick()
	if len(f.starts) != 3 || f.last("shop") == shop {
		t.Fatalf("not started again: %v", f.starts)
	}
	if !slices.ContainsFunc(*lines, func(l string) bool { return strings.Contains(l, "shop: changed") }) {
		t.Errorf("logs %v", *lines)
	}
}

func TestChildEnv(t *testing.T) {
	got := childEnv([]string{"PATH=/bin", "ACCOUNT_ID=old", "DATA_DIR=/old", "WA_PAIR_NUMBER=62800000001", "LOG_LEVEL=warn"}, "shop", "/data")
	want := []string{"PATH=/bin", "LOG_LEVEL=warn", "ACCOUNT_ID=shop", "DATA_DIR=/data"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("childEnv = %v", got)
	}
}

func TestPrefixWriter(t *testing.T) {
	var b strings.Builder
	p := &prefixWriter{w: &b, prefix: "[shop] "}
	p.Write([]byte("one\ntw"))
	p.Write([]byte("o\nthree"))
	p.flush()
	if got := b.String(); got != "[shop] one\n[shop] two\n[shop] three\n" {
		t.Fatalf("got %q", got)
	}
}

// No ACCOUNT_ID runs the supervisor over hub.db, made when it isn't there.
func TestNoAccountRunsTheSupervisor(t *testing.T) {
	dir := t.TempDir()
	vars := map[string]string{"DATA_DIR": dir}
	var out syncBuf
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	code := run(ctx, env{getenv: func(k string) string { return vars[k] }, cwd: dir, out: &out})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "[supervisor] running the accounts in "+filepath.Join(dir, "hub.db")) {
		t.Fatalf("out %s", out.String())
	}
}
