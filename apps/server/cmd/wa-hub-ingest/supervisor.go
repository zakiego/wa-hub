package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zakiego/wa-hub/internal/hubdb"
)

// The supervisor (ADR 0010, 0012) runs every account's socket: it is what
// wa-hub-ingest does with no ACCOUNT_ID. It reads the accounts in hub.db every
// ReloadEvery and keeps one child process per account, each this same binary
// with ACCOUNT_ID set to the account. One socket per process still holds
// (ADR 0003): a crash or a park stays with its own child. A child whose
// account changed (its label, policy or storage) starts again, since a child
// reads its account once, at start.
const (
	ReloadEvery = 5 * time.Second
	// StopGrace is how long a child gets after SIGTERM before SIGKILL. It is
	// longer than DrainTimeout, so a child drains its queue first, and
	// shorter than the container's stop_grace_period.
	StopGrace = 20 * time.Second
	// A child that ran this long before it exited starts again at once; one
	// that dies sooner waits 1 s, 2 s, 4 s and so on, up to MaxBackoff.
	healthyRun = 60 * time.Second
	MaxBackoff = 60 * time.Second
)

// proc is one running child.
type proc interface {
	Signal(os.Signal) error
	Kill() error
}

// starter starts the child for account id. exited is called once, from any
// goroutine, when the child ends.
type starter func(id string, exited func(error)) (proc, error)

type childExit struct {
	id  string
	err error
}

type child struct {
	id string
	// version is the account as the child was asked to run it. A new one
	// restarts a running child.
	version  string
	p        proc // nil while not running
	wanted   bool
	started  time.Time
	failures int
	retryAt  time.Time
	stopAt   time.Time // when SIGTERM went out; zero when not stopping
	killed   bool
}

// supervisor is the children's state. Every method runs on run's goroutine;
// only exited calls come in from others, through exits.
type supervisor struct {
	start    starter
	now      func() time.Time
	logf     func(string, ...any)
	grace    time.Duration
	children map[string]*child
	exits    chan childExit
}

func newSupervisor(start starter, now func() time.Time, logf func(string, ...any)) *supervisor {
	return &supervisor{start: start, now: now, logf: logf, grace: StopGrace, children: map[string]*child{}, exits: make(chan childExit, 64)}
}

// reconcile is reconcileVersions with every account at one version.
func (s *supervisor) reconcile(ids []string) {
	want := make(map[string]string, len(ids))
	for _, id := range ids {
		want[id] = ""
	}
	s.reconcileVersions(want)
}

// reconcileVersions makes the wanted set want, account id to version: new
// accounts start, changed ones start again, removed ones get SIGTERM.
func (s *supervisor) reconcileVersions(want map[string]string) {
	for id, version := range want {
		c := s.children[id]
		if c == nil {
			s.children[id] = &child{id: id, version: version, wanted: true, retryAt: s.now()}
			continue
		}
		c.wanted = true
		if c.version == version {
			continue
		}
		c.version = version
		if c.p != nil && c.stopAt.IsZero() {
			// exited starts it again at once, as for one removed and added
			// back while it stopped.
			s.logf("[supervisor] %s: changed; starting again", id)
			c.stopAt = s.now()
			c.p.Signal(syscall.SIGTERM)
		}
	}
	for id, c := range s.children {
		if _, ok := want[id]; ok {
			continue
		}
		c.wanted = false
		if c.p == nil {
			delete(s.children, id)
			continue
		}
		if c.stopAt.IsZero() {
			s.logf("[supervisor] %s: removed; stopping", id)
			c.stopAt = s.now()
			c.p.Signal(syscall.SIGTERM)
		}
	}
	s.tick()
}

// tick starts what is due and kills what outlived its grace.
func (s *supervisor) tick() {
	now := s.now()
	for _, id := range s.ids() {
		c := s.children[id]
		switch {
		case c.p == nil && c.wanted && !now.Before(c.retryAt):
			s.launch(c)
		case c.p != nil && !c.stopAt.IsZero() && !c.killed && now.Sub(c.stopAt) >= s.grace:
			s.logf("[supervisor] %s: still running %s after SIGTERM; killing", c.id, s.grace)
			c.killed = true
			c.p.Kill()
		}
	}
}

func (s *supervisor) launch(c *child) {
	id := c.id
	p, err := s.start(id, func(err error) { s.exits <- childExit{id, err} })
	if err != nil {
		s.logf("[supervisor] %s: could not start: %v", id, err)
		s.backoff(c)
		return
	}
	c.p, c.started, c.stopAt, c.killed = p, s.now(), time.Time{}, false
	s.logf("[supervisor] %s: started", id)
}

func (s *supervisor) backoff(c *child) {
	c.failures++
	d := time.Second << min(c.failures-1, 6)
	d = min(d, MaxBackoff)
	c.retryAt = s.now().Add(d)
	s.logf("[supervisor] %s: starting again in %s", c.id, d)
}

// exited records a child's end: gone for good when its account was
// removed, started again (after a backoff when it died young) otherwise.
func (s *supervisor) exited(id string, err error) {
	c := s.children[id]
	if c == nil || c.p == nil {
		return
	}
	c.p = nil
	stopping := !c.stopAt.IsZero()
	c.stopAt, c.killed = time.Time{}, false
	if !c.wanted {
		s.logf("[supervisor] %s: stopped", id)
		delete(s.children, id)
		return
	}
	if stopping {
		// Changed, or removed and added back, while it stopped: start the
		// new one now.
		c.retryAt = s.now()
		return
	}
	if err == nil {
		err = fmt.Errorf("exit status 0")
	}
	s.logf("[supervisor] %s: exited: %v", id, err)
	if s.now().Sub(c.started) >= healthyRun {
		c.failures = 0
	}
	s.backoff(c)
}

func (s *supervisor) running() int {
	n := 0
	for _, c := range s.children {
		if c.p != nil {
			n++
		}
	}
	return n
}

func (s *supervisor) ids() []string {
	ids := make([]string, 0, len(s.children))
	for id := range s.children {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// run keeps the children in line with load until ctx ends, then stops them
// all: SIGTERM, then SIGKILL after the grace period.
func (s *supervisor) run(ctx context.Context, load func() (map[string]string, error), reloadEvery, tickEvery time.Duration) {
	reload := func() {
		want, err := load()
		if err != nil {
			// Keep what runs: a read that fails must not stop every socket.
			s.logf("[supervisor] %v", err)
			return
		}
		s.reconcileVersions(want)
	}
	reload()
	last := s.now()
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case e := <-s.exits:
			s.exited(e.id, e.err)
		case <-t.C:
			if s.now().Sub(last) >= reloadEvery {
				last = s.now()
				reload()
			} else {
				s.tick()
			}
		case <-ctx.Done():
			s.shutdown(tickEvery)
			return
		}
	}
}

func (s *supervisor) shutdown(tickEvery time.Duration) {
	s.logf("[supervisor] stopping %d children", s.running())
	s.reconcile(nil)
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for s.running() > 0 {
		select {
		case e := <-s.exits:
			s.exited(e.id, e.err)
		case <-t.C:
			s.tick()
		}
	}
}

// supervise is wa-hub-ingest with no ACCOUNT_ID.
func supervise(ctx context.Context, e env, dataDir string) int {
	logf := func(f string, a ...any) { fmt.Fprintf(e.out, f+"\n", a...) }
	path := hubPath(dataDir)
	hub, err := hubdb.Open(ctx, path, nowMs)
	if err != nil {
		logf("[supervisor] %v", err)
		return 1
	}
	defer hub.Close()
	exe, err := os.Executable()
	if err != nil {
		logf("[supervisor] %v", err)
		return 1
	}
	logf("[supervisor] running the accounts in %s, one process each", path)
	start := func(id string, exited func(error)) (proc, error) {
		// Under go test the executable is the test binary, and a child of
		// it would run every test again, supervisor included.
		if strings.HasSuffix(exe, ".test") {
			return nil, fmt.Errorf("not starting %s from a test binary", exe)
		}
		cmd := exec.Command(exe)
		cmd.Dir = e.cwd
		cmd.Env = childEnv(os.Environ(), id, dataDir)
		out := &prefixWriter{w: e.out, prefix: "[" + id + "] "}
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		go func() {
			err := cmd.Wait()
			out.flush()
			exited(err)
		}()
		return cmd.Process, nil
	}
	load := func() (map[string]string, error) {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		list, err := hub.Accounts(rctx)
		if err != nil {
			return nil, fmt.Errorf("accounts: %w", err)
		}
		want := make(map[string]string, len(list))
		for _, a := range list {
			b, err := json.Marshal(a)
			if err != nil {
				return nil, err
			}
			want[a.ID] = string(b)
		}
		return want, nil
	}
	newSupervisor(start, time.Now, logf).run(ctx, load, ReloadEvery, time.Second)
	return 0
}

// childEnv is env for one child: ACCOUNT_ID is the account, DATA_DIR the
// supervisor's, so the child's archive and hub.db are the files the app
// opens. A pair number set on the supervisor is for no child in particular,
// so it goes.
func childEnv(env []string, id, dataDir string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "ACCOUNT_ID" || k == "DATA_DIR" || k == "WA_PAIR_NUMBER" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "ACCOUNT_ID="+id, "DATA_DIR="+dataDir)
}

// prefixWriter puts prefix before each line a child writes.
type prefixWriter struct {
	mu     sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		line := append([]byte(p.prefix), p.buf[:i+1]...)
		p.buf = p.buf[i+1:]
		if _, err := p.w.Write(line); err != nil {
			return len(b), err
		}
	}
	return len(b), nil
}

func (p *prefixWriter) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) > 0 {
		p.w.Write(append(append([]byte(p.prefix), p.buf...), '\n'))
		p.buf = nil
	}
}
