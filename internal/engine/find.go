package engine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/babarot/tfx/internal/logging"
)

// The finder lists everything under a directory for the screen to narrow
// as the user types. The listing is the engine's, as every read of the
// disk is (ADR-001), but it is made by a program the engine is given
// (Options.Find), which walks the directory itself: the limits on reads
// at once do not reach it, so it runs only when the user starts it, one
// at a time, and stops when the screen asks.

// Finding is what the finder found since the last event of its find.
type Finding struct {
	// Gen is the find it belongs to, as Find returned it. The engine sends
	// only events of the latest find, but one sent just before a Find or a
	// StopFind may still be in the channel: the screen drops an event whose
	// Gen is not its finder's.
	Gen uint64
	// Found are the entries found since the last event.
	Found []Found
	// Done says the find ended: everything is found, or Err says why not.
	// Capped says it was stopped at MaxFound entries.
	Done   bool
	Capped bool
	Err    error
}

// ErrNoFinder ends a find when the engine was given no finder.
var ErrNoFinder = errors.New("no finder")

// Found is an entry the finder found: its path relative to the directory
// searched, and whether it is a directory.
type Found struct {
	Path string
	Dir  bool
}

// MaxFound is the most entries a find sends: past it, the program is
// stopped. It is a constant: past it, narrowing as one types is too slow
// to be of use, and the user narrows the directory instead.
const MaxFound = 100_000

// The finder's entries are sent at most every findFlush, or once
// findBatch of them are waiting, so that a fast program does not send an
// event for each read of its output, and a slow one still shows what it
// found.
const (
	findFlush = 100 * time.Millisecond
	findBatch = 4096
)

// findRun is the find running.
type findRun struct {
	gen    uint64
	cancel context.CancelFunc
}

// Find starts listing everything under dir, the hidden files among them
// when hidden is set, and returns the generation its events carry. A find
// still running is stopped: its events are no longer sent. With no finder
// given, the find ends at once with ErrNoFinder.
func (e *Engine) Find(dir string, hidden bool) uint64 {
	dir = filepath.Clean(dir)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopFind()
	e.gens++
	gen := e.gens
	if e.find == nil {
		e.events.push(Event{Find: &Finding{Gen: gen, Done: true, Err: ErrNoFinder}})
		return gen
	}
	ctx, cancel := context.WithCancel(e.ctx)
	e.finding = &findRun{gen: gen, cancel: cancel}
	e.begin()
	go e.runFind(ctx, gen, dir, hidden)
	return gen
}

// StopFind stops the find of gen, when it is still running. Nothing of it
// is sent after.
func (e *Engine) StopFind(gen uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finding != nil && e.finding.gen == gen {
		e.stopFind()
	}
}

// stopFind stops the find running. e.mu is held.
func (e *Engine) stopFind() {
	if e.finding != nil {
		e.finding.cancel()
		e.finding = nil
	}
}

// runFind runs the finder for the find of gen, and sends what it finds, a
// batch at a time, while gen is the latest find.
func (e *Engine) runFind(ctx context.Context, gen uint64, dir string, hidden bool) {
	start := time.Now()
	e.log.Info("find", logging.KeyDir, dir, "hidden", hidden)
	var (
		mu      sync.Mutex
		pending []Found
		total   int
		capped  bool
		sent    = time.Now()
	)
	// send sends what is pending, when gen is still the latest find. mu is
	// held.
	send := func(last bool, err error) {
		if len(pending) == 0 && !last {
			return
		}
		ev := Event{Find: &Finding{Gen: gen, Found: pending, Done: last, Capped: capped, Err: err}}
		pending, sent = nil, time.Now()
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.finding == nil || e.finding.gen != gen || e.ctx.Err() != nil {
			return
		}
		e.events.push(ev)
	}
	tick, stopTick := e.ticker(findFlush)
	ticking := make(chan struct{})
	go func() {
		defer close(ticking)
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick:
				mu.Lock()
				send(false, nil)
				mu.Unlock()
			}
		}
	}()
	runCtx, stopRun := context.WithCancel(ctx)
	err := e.find(runCtx, dir, hidden, func(items []string) {
		mu.Lock()
		defer mu.Unlock()
		if capped {
			return
		}
		for _, item := range items {
			if total == MaxFound {
				capped = true
				stopRun()
				break
			}
			f, ok := parseFound(dir, item)
			if !ok {
				continue
			}
			pending = append(pending, f)
			total++
		}
		if len(pending) >= findBatch || time.Since(sent) >= findFlush {
			send(false, nil)
		}
	})
	stopRun()
	stopTick()
	mu.Lock()
	if capped || ctx.Err() != nil {
		// Stopped on purpose: what the program said of it is not news.
		err = nil
	}
	mu.Unlock()
	stopped := ctx.Err() != nil
	e.log.Info("found", logging.KeyDir, dir, logging.KeyEntries, total, "capped", capped, "stopped", stopped,
		logging.KeyDurationMS, time.Since(start).Milliseconds(), logging.KeyErr, errString(err))
	mu.Lock()
	send(true, err)
	mu.Unlock()
	e.mu.Lock()
	if e.finding != nil && e.finding.gen == gen {
		e.finding.cancel()
		e.finding = nil
	}
	e.mu.Unlock()
	// The ticking goroutine ends with ctx, which is canceled by now.
	<-ticking
	e.mu.Lock()
	e.ended()
	e.mu.Unlock()
}

// parseFound is an item of the finder's output as an entry: a path under
// dir, as the program writes it, a directory ending in a slash. A program
// that marks no directory has every entry taken as a file. The item is
// "" or dir itself when it names nothing under dir.
func parseFound(dir, item string) (Found, bool) {
	isDir := strings.HasSuffix(item, "/")
	p := strings.TrimRight(item, "/")
	prefix := strings.TrimSuffix(dir, "/") + "/"
	switch {
	case strings.HasPrefix(p, prefix):
		p = p[len(prefix):]
	case strings.HasPrefix(p, "./"):
		p = p[2:]
	case filepath.IsAbs(p):
		// Not under dir: nothing the screen can go to from there.
		return Found{}, false
	}
	if p == "" || p == "." {
		return Found{}, false
	}
	return Found{Path: p, Dir: isDir}, true
}
