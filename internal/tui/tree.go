package tui

import (
	"fmt"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// A tab shows its directory as a list or as a tree. In the tree, a
// directory is opened in place under its row: it gets a view of the
// engine of its own, read, watched and polled as the tab's own directory
// is, and folding it forgets the view. Each level is in the tab's order,
// with its hidden files or without.
//
// The tree is no more than the rows shown: an operation acts on the rows
// marked, or the row under the cursor, by their paths, as in a list, and
// copies and moves into the other tab's directory, never into a directory
// open in its tree.

// The most directories a tab keeps open in its tree: each is read and
// watched, or polled, on its own. A network volume, where each is polled
// and a read may cost a call per entry, takes fewer. They are constants:
// what a volume bears is not a matter of taste.
const (
	maxOpenLocal   = 64
	maxOpenNetwork = 8
)

// treeIndent is how many cells each level of a tree is indented by, and
// treeGlyph how many the mark of a directory, open or folded, takes before
// a name: a row that is no directory leaves them blank, so that the names
// of a level line up.
const (
	treeIndent = 2
	treeGlyph  = 2
)

// treeLead is how many cells come before r's mark in a tree, after the
// lead of every row. Drawing and the mouse both take it from here, so that
// a click on a mark lands on the mark drawn.
func treeLead(r row) int { return r.depth * treeIndent }

// newView is a view of the engine no other listing has.
func (m *Model) newView() engine.View {
	m.views++
	return m.views
}

// toggleTree shows p as a tree, or as a list again. Back to a list, every
// directory open in the tree is folded, with the marks in it, and a cursor
// in one goes to the row of the directory it is in at the top.
func (m *Model) toggleTree(p *tab) {
	if !p.tree {
		p.tree = true
		m.line.Say(m.now(), m.treeWords())
		return
	}
	// The row at the top that the cursor is in, or on.
	if p.cursorDir != "" && p.cursorDir != p.path && inside(p.cursorDir, p.path) {
		top := p.cursorDir
		for filepath.Dir(top) != p.path {
			top = filepath.Dir(top)
		}
		p.cursorDir, p.cursorName = p.path, filepath.Base(top)
	}
	if p.gone != nil && p.goneDir != p.path {
		p.gone = nil
	}
	before := len(p.marks)
	p.tree = false
	p.prune()
	p.dropMarks()
	p.placeCursor()
	p.settleCursor()
	said := "list"
	if n := before - len(p.marks); n > 0 {
		said += "; unmarked " + plural(n, "file") + " in the directories folded"
	}
	m.line.Say(m.now(), said)
}

// treeWords says what the keys do in a tree.
func (m *Model) treeWords() string {
	said := "tree"
	key := func(a string) string {
		if ks := m.km.Keys(keymap.Action(a)); len(ks) > 0 {
			return ks[0]
		}
		return ""
	}
	if u, f, o := key("unfold"), key("fold"), key("open"); u != "" && f != "" && o != "" {
		said += fmt.Sprintf(": %s opens in place, %s folds, %s makes the directory the tab's", u, f, o)
	}
	return said
}

// unfold opens in place the directory under p's cursor, or goes to its
// first row when it is open already; on a file, it shows it in the
// viewer, a zip among them, which is entered only as the tab's directory.
// In a list it opens, as open does.
func (m *Model) unfold(p *tab) tea.Cmd {
	if !p.tree || p.cursor == -1 {
		return m.enter(p)
	}
	r, ok := p.current()
	if !ok || r.gone {
		return nil
	}
	switch r.Kind {
	case model.KindDir:
		if d := p.opened[r.path()]; d != nil {
			if rs := p.rows(); p.cursor+1 < len(rs) && rs[p.cursor+1].depth > r.depth {
				p.moveTo(p.cursor + 1)
			}
			return nil
		}
		m.openIn(p, r)
	case model.KindFile:
		return m.openViewer(r.path(), r.Size, r.pending)
	default:
		return m.enter(p)
	}
	return nil
}

// openIn opens the directory of row r in p's tree, when the tab keeps no
// more open than it may.
func (m *Model) openIn(p *tab, r row) {
	if m.stillReading(p) {
		return
	}
	parent := p.listingAt(r.dir)
	if parent == nil {
		return
	}
	network := 0
	for _, d := range p.opened {
		if d.vol.Network {
			network++
		}
	}
	switch {
	case len(p.opened) >= maxOpenLocal:
		m.line.Refuse(m.now(), fmt.Sprintf("unfold: %d directories are open in this tab; fold some first", maxOpenLocal))
		return
	case parent.vol.Network && network >= maxOpenNetwork:
		m.line.Refuse(m.now(), fmt.Sprintf("unfold: %d directories on network volumes are open in this tab; fold some first", maxOpenNetwork))
		return
	}
	path := r.path()
	// Until it is read, it is taken to be on the volume of the directory
	// it is in.
	d := &listing{view: m.newView(), path: path, vol: parent.vol, fresh: map[string]time.Time{}}
	p.eng = m.eng
	d.gen = m.eng.Open(d.view, path)
	p.opened[path] = d
	p.touched = true
	m.log.Debug("unfold", logging.KeyDir, path)
}

// fold folds the directory under p's cursor when it is open, or goes to
// the row of the directory the cursor's row is in; at the top, it goes up
// as parent does. In a list it goes up.
func (m *Model) fold(p *tab) {
	if !p.tree || p.cursor == -1 {
		m.parent(p)
		return
	}
	rs := p.rows()
	if p.cursor < 0 || p.cursor >= len(rs) {
		return
	}
	r := rs[p.cursor]
	if !r.loading && p.opened[r.path()] != nil {
		m.foldAt(p, r.path())
		return
	}
	if r.depth == 0 {
		m.parent(p)
		return
	}
	// The directory's row: the one above whose path is the row's
	// directory.
	for i := p.cursor - 1; i >= 0; i-- {
		if rs[i].path() == r.dir {
			p.moveTo(i)
			return
		}
	}
}

// foldAt folds dir in p's tree, and says how many marks it took away.
func (m *Model) foldAt(p *tab, dir string) {
	before := len(p.marks)
	p.touched = true
	p.fold(dir)
	p.placeCursor()
	p.settleCursor()
	if n := before - len(p.marks); n > 0 {
		m.line.Say(m.now(), fmt.Sprintf("unmarked %s in %s/: what is folded is not acted on", plural(n, "file"), name.Display(filepath.Base(dir))))
	}
}

// toggleAt opens or folds, as a click on its mark does, the directory of
// row i of p.
func (m *Model) toggleAt(p *tab, i int) {
	rs := p.rows()
	if i < 0 || i >= len(rs) {
		return
	}
	r := rs[i]
	p.moveTo(i)
	if r.gone || r.loading || r.Kind != model.KindDir {
		return
	}
	if p.opened[r.path()] != nil {
		m.foldAt(p, r.path())
		return
	}
	m.openIn(p, r)
}

// closeTrees forgets the views of every directory open in a tree, as tfx
// quits.
func (m *Model) closeTrees() {
	for _, pn := range m.panes {
		for _, t := range pn.tabs {
			if t.eng != nil {
				t.closeAll()
			}
		}
	}
}

// dirHold is what a popup that acts on files of a tab holds of the
// directories they are in, as the tab showed them when it opened: the
// listing of each. A directory folded since, even if opened again, is no
// longer its listing, and its files may be another directory's by now.
type dirHold struct {
	pane *tab
	dirs map[string]*listing
}

// holdDirs holds the directories of paths, and those of dirs, in p.
func holdDirs(p *tab, paths []string, dirs ...string) dirHold {
	h := dirHold{pane: p, dirs: map[string]*listing{}}
	for _, path := range paths {
		dirs = append(dirs, filepath.Dir(path))
	}
	for _, d := range dirs {
		h.dirs[d] = p.listingAt(d)
	}
	return h
}

// gone is a directory held that the tab no longer shows as it did, ""
// when there is none.
func (h dirHold) gone() string {
	if h.pane == nil {
		return ""
	}
	for d, l := range h.dirs {
		if l == nil || h.pane.listingAt(d) != l {
			return d
		}
	}
	return ""
}

// holder is a popup that acts on files of a tab: it holds the directories
// they are in.
type holder interface {
	held() dirHold
}

// dropStalePopup closes the popup open when a directory of the files it
// acts on was folded since it opened, and says why: accepted, it would act
// on paths that may name files of another directory now.
func (m *Model) dropStalePopup() {
	h, ok := m.pop.(holder)
	if !ok {
		return
	}
	if r, ok := m.pop.(*renamePopup); ok && r.running {
		return
	}
	d := h.held().gone()
	if d == "" {
		return
	}
	title := m.pop.spec(m).title
	m.closePopup()
	m.line.Refuse(m.now(), title+": closed, since "+name.Display(filepath.Base(d))+"/ was folded and its files may not be the ones chosen")
}
