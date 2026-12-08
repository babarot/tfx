package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/logging"
)

// quickLookState is a Quick Look window tfx opened. It has a context of
// its own, so that it is stopped apart from the other commands, and it is
// not counted among those running: it stays open as long as the user
// looks at it.
type quickLookState struct {
	gen    uint64
	paths  []string
	cancel context.CancelFunc
	ctx    context.Context
	// done is closed once its program has ended.
	done chan struct{}
}

// quickLookEnded says the Quick Look window of gen has ended: closed from
// its own window, or stopped.
type quickLookEnded struct {
	gen uint64
	err error
}

// sameFiles reports whether a and b are the same paths, in any order.
func sameFiles(a, b []string) bool {
	a, b = slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b))
	return slices.Equal(a, b)
}

// quickLook shows the targets of p in Quick Look, or closes the window
// when it shows just those. A window open for other files is stopped
// first, so there are never two. It does not follow the cursor.
func (m *Model) quickLook(p *tab) tea.Cmd {
	if m.set.QuickLook == nil {
		m.line.Refuse(m.now(), "Quick Look is macOS only")
		return nil
	}
	paths, shown := m.targets(p)
	if len(paths) == 0 {
		return nil
	}
	prev := m.ql
	// Every window waits for the one started before it, which may be
	// stopped and not ended yet.
	before := m.qlDone
	m.stopQuickLook()
	if prev != nil && sameFiles(prev.paths, paths) {
		return nil
	}
	m.qlGen++
	q := &quickLookState{gen: m.qlGen, paths: paths, done: make(chan struct{})}
	q.ctx, q.cancel = context.WithCancel(context.Background())
	m.ql, m.qlDone = q, q.done
	m.log.Info("quick look", logging.KeyPaths, strings.Join(paths, "\n"))
	m.line.Say(m.now(), "Quick Look: "+items(shown))
	run := m.set.QuickLook
	return func() tea.Msg {
		if before != nil {
			// The window before is gone before this one opens.
			<-before
		}
		err := run(q.ctx, paths)
		close(q.done)
		return quickLookEnded{gen: q.gen, err: err}
	}
}

// stopQuickLook stops the Quick Look window open, if any. Its end is not
// said: the message that comes is of a window that is no longer the one
// open.
func (m *Model) stopQuickLook() {
	if m.ql != nil {
		m.ql.cancel()
		m.ql = nil
	}
}

// qlStopWait is how long tfx waits for a Quick Look window to end as it
// quits: as long as a command is given to end after it is stopped.
const qlStopWait = time.Second + 500*time.Millisecond

// closeQuickLook stops the Quick Look window and waits for its program to
// end, for at most limit, so that quitting does not leave it behind.
func (m *Model) closeQuickLook(limit time.Duration) {
	m.stopQuickLook()
	if m.qlDone == nil {
		return
	}
	select {
	case <-m.qlDone:
	case <-time.After(limit):
	}
}

// quickLookEnded takes the end of a Quick Look window: the one open is
// forgotten, whether the user closed it from its own window or it failed.
func (m *Model) quickLookEnded(msg quickLookEnded) {
	if m.ql == nil || m.ql.gen != msg.gen {
		return
	}
	paths := m.ql.paths
	m.ql.cancel()
	m.ql = nil
	if msg.err != nil {
		m.log.Error("quick look failed", logging.KeyPaths, strings.Join(paths, "\n"), logging.KeyErr, msg.err.Error(), logging.Stderr(msg.err))
		m.fail("Quick Look: " + msg.err.Error())
	}
}
