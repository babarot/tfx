package tui

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
)

// row is an entry as a tab shows it.
type row struct {
	model.Entry
	// disp is the name to draw (see name.Display).
	disp string
	// pending marks an entry known by its name and kind alone: its size
	// and time are still being read.
	pending bool
	// gone marks an entry that left the directory while the cursor was on
	// it: it stays, as it was last seen, until the cursor leaves it.
	gone bool
	// left marks a file a tfx wrote for a moment and left, when it stopped
	// before it could remove it.
	left bool
}

// tab is a directory a pane shows: its rows, the cursor and the marks.
// A pane has tabs, and shows one of them at a time.
type tab struct {
	view engine.View
	// path is the directory shown, absolute and clean.
	path string
	// gen is the generation of the open of path; events of others are
	// dropped.
	gen uint64
	// partial says the listing shown is of names alone, the rest to come.
	partial bool
	// loaded is true once a result of gen came; err is its error.
	loaded bool
	err    error
	vol    model.Volume
	// all are the rows of the directory as last read, in no order, and
	// list those of them shown, in the tab's order; gone, when set, is
	// shown at goneAt among them.
	all    []row
	list   []row
	gone   *row
	goneAt int
	// sort is the order of list, and showHidden says it has the hidden
	// files: the tab's own, kept as it opens other directories.
	sort       Sort
	showHidden bool
	// cursor is the index of the row under the cursor, and cursorName its
	// name on the disk. -1 is the parent row, which is not an entry: no
	// row is under the cursor there, so nothing that acts on the row under
	// the cursor can act on the parent directory.
	cursor     int
	cursorName string
	// touched is false until the user moves the cursor in this directory:
	// until then the cursor keeps its row, not its name, so that rows
	// coming in do not move it.
	touched bool
	// top is the first line drawn (see line).
	top int
	// marks are the names marked.
	marks map[string]bool
	// back is the name the cursor goes to once the directory is read: the
	// directory just left, when going up. from is the directory to go back
	// to if the open fails; "" when there is none to go back to.
	back string
	from string
	// renaming are the inodes of files being renamed in this directory:
	// when the cursor's name goes, a row with its inode is the same file
	// under its new name, and the cursor goes with it. A mark goes when the
	// rename fails, when a listing has the inode under the cursor's new
	// name, or when the tab opens another directory; it is not kept longer,
	// since an inode freed and used again by a new file is not the file
	// the cursor was on.
	renaming map[uint64]bool
	// run is the run's ID: the files this run is writing are not shown.
	run string
	// fresh are the names that came or changed in a listing after the
	// first of this open, and until when each stands out. listed is true
	// once a listing came that later ones are compared with: not after a
	// failed read, whose empty list is no listing.
	fresh  map[string]time.Time
	listed bool
	// reshown is true from when the tab is shown again until a whole
	// listing or an error comes: until then it shows the rows it had when
	// hidden, which no operation acts on or into.
	reshown bool
}

// freshFor is how long a row that came or changed stands out.
const freshFor = 3 * time.Second

// isFresh says the row named n stands out at now.
func (p *tab) isFresh(n string, now time.Time) bool { return p.fresh[n].After(now) }

// freshUntil is the soonest a row stops standing out after now; zero when
// none stands out.
func (p *tab) freshUntil(now time.Time) time.Time {
	var due time.Time
	for n, until := range p.fresh {
		if !until.After(now) {
			delete(p.fresh, n)
			continue
		}
		if due.IsZero() || until.Before(due) {
			due = until
		}
	}
	return due
}

func newTab(v engine.View) *tab {
	return &tab{view: v, marks: map[string]bool{}, renaming: map[uint64]bool{}}
}

// rows are the rows shown, the gone one among them.
func (p *tab) rows() []row {
	if p.gone == nil {
		return p.list
	}
	rs := make([]row, 0, len(p.list)+1)
	rs = append(rs, p.list[:p.goneAt]...)
	rs = append(rs, *p.gone)
	return append(rs, p.list[p.goneAt:]...)
}

// parentOf is the directory above dir, "" at the root.
func parentOf(dir string) string {
	up := filepath.Dir(dir)
	if up == dir {
		return ""
	}
	return up
}

// hasParent says the tab shows the parent row: wherever going up goes
// somewhere.
func (p *tab) hasParent() bool { return p.path != "" && parentOf(p.path) != "" }

// low is the lowest the cursor goes: -1, the parent row, when there is
// one.
func (p *tab) low() int {
	if p.hasParent() {
		return -1
	}
	return 0
}

// line is where row i of rows (-1 the parent row) is drawn, counted from
// the first line of the list; at is the row drawn at line l. Every move
// between a row and a line goes through these two.
func (p *tab) line(i int) int { return i - p.low() }
func (p *tab) at(l int) int   { return l + p.low() }

// lines is how many lines the list takes: the rows and the parent row.
func (p *tab) lines() int { return len(p.rows()) - p.low() }

// clickParent puts the cursor on the parent row, as a click on it does:
// the one way to choose a row while the directory is read.
func (p *tab) clickParent() {
	if !p.hasParent() {
		return
	}
	if p.loaded {
		p.moveTo(-1)
		return
	}
	p.touched = true
	p.cursor, p.cursorName = -1, ""
}

// current is the row under the cursor; none on the parent row.
func (p *tab) current() (row, bool) {
	rs := p.rows()
	if p.cursor < 0 || p.cursor >= len(rs) {
		return row{}, false
	}
	return rs[p.cursor], true
}

// moveTo puts the cursor on row i of rows (-1 the parent row), as the
// user asked. Leaving the gone row takes it away. While the directory is
// read it does nothing: a key typed ahead, such as down then enter, then
// acts on what comes as it would once it came.
func (p *tab) moveTo(i int) {
	if !p.loaded {
		return
	}
	p.touched = true
	n := len(p.rows())
	if n == 0 {
		p.cursor, p.cursorName = p.low(), ""
		return
	}
	i = max(p.low(), min(i, n-1))
	if p.gone != nil && i != p.goneAt {
		if i > p.goneAt {
			i--
		}
		p.gone = nil
	}
	p.cursor, p.cursorName = i, ""
	if r, ok := p.current(); ok {
		p.cursorName = r.Name
	}
}

// open starts showing dir: rows come with the engine's result. back is
// the name to put the cursor on then, from the directory to go back to if
// dir cannot be read.
func (p *tab) open(eng Engine, dir, back, from string) {
	p.path = filepath.Clean(dir)
	p.gen = eng.Open(p.view, p.path)
	p.loaded, p.err, p.partial = false, nil, false
	p.all, p.list, p.gone = nil, nil, nil
	p.cursor, p.cursorName, p.touched, p.top = 0, "", false, 0
	p.marks = map[string]bool{}
	p.renaming = map[uint64]bool{}
	p.fresh, p.listed = map[string]time.Time{}, false
	p.reshown = false
	p.back, p.from = back, from
}

// show reads the tab again as it is shown, keeping what it had: the rows
// until the listing comes, the cursor, the marks. A tab never read is
// opened again.
func (p *tab) show(eng Engine) {
	if !p.loaded {
		p.open(eng, p.path, p.back, p.from)
		return
	}
	p.gen = eng.Open(p.view, p.path)
	p.reshown = true
	// The cursor goes with its name, not its row, when the listing comes:
	// what came while the tab was hidden is not to move it to another file.
	if p.cursorName != "" {
		p.touched = true
	}
}

// hide is done as the tab stops being shown. It forgets the files being
// renamed: a hidden tab gets no listing to see them by, and an inode kept
// long may be another file's by the time it is shown.
func (p *tab) hide() {
	clear(p.renaming)
}

// apply takes a result of the engine for this tab. It reports false when
// the result belongs to an open left since, and the error of a directory
// that could not be entered, which the caller tells of and goes back from.
func (p *tab) apply(ev engine.Event, now time.Time) (ok bool, failed error) {
	if ev.Gen != p.gen {
		return false, nil
	}
	if p.reshown && ev.Err == nil && ev.Listing.Partial {
		// The names alone, sent first: the rows shown are worth more
		// until the whole listing comes.
		return true, nil
	}
	p.reshown = false
	first := !p.loaded
	p.loaded = true
	p.vol = ev.Listing.Volume
	if ev.Err != nil {
		// Names alone do not settle that the directory can be entered.
		if (first || p.partial) && p.from != "" {
			p.partial = false
			return true, ev.Err
		}
		p.partial = false
		p.err = ev.Err
		p.all, p.list, p.gone, p.listed = nil, nil, nil, false
		p.cursor, p.cursorName = p.low(), ""
		return true, nil
	}
	p.err = nil
	// Rows stand out when they come or change after the first listing
	// of this open; the listing that fills in names sent first is part of
	// the first.
	settled := p.listed && !p.partial
	p.partial = ev.Listing.Partial
	if !p.partial {
		p.from = ""
	}
	prev := p.list
	p.all = rowsOf(p.shown(ev.Listing.Entries))
	if ev.Listing.Partial {
		for i := range p.all {
			p.all[i].pending = true
		}
	}
	p.list = arrange(p.all, p.sort, p.showHidden)
	p.dropMarks()
	if settled {
		p.markFresh(prev, now)
	}
	p.listed = true
	switch {
	case first:
		// The first entry, or the one just left when going up; the parent
		// row only when it was clicked while the directory was read, or
		// when there is no entry.
		if p.cursor != -1 {
			p.cursor = 0
		}
		if i := p.index(p.back); p.back != "" && i >= 0 {
			p.cursor = i
			p.touched = true
		}
		p.back = ""
	case !p.touched && !p.sort.byAttributes() && p.gone == nil:
		// The cursor keeps its row. In an order by size or time it
		// follows its file instead, as a moved one does: a listing that
		// fills in the sizes and times of names sent first, or a poll that
		// sees one change, moves rows there. A gone row, which such an
		// order may have left under an untouched cursor before the order
		// was changed, stays until the cursor leaves it.
	default:
		p.follow(prev)
	}
	p.cursor = max(p.low(), min(p.cursor, len(p.rows())-1))
	p.cursorName = ""
	if r, ok := p.current(); ok {
		p.cursorName = r.Name
	}
	return true, nil
}

// follow keeps the cursor on the name it was on. When the name is gone,
// its row, as prev had it, stays where it was, marked gone, with the
// cursor on it.
//
// A gone row whose name comes back is no longer gone: the cursor stays on
// it as the file it was on.
func (p *tab) follow(prev []row) {
	if p.gone != nil && p.index(p.gone.Name) >= 0 {
		p.gone = nil
	}
	if p.gone != nil {
		p.goneAt = min(p.goneAt, len(p.list))
		p.cursor = p.goneAt
		return
	}
	if i := p.index(p.cursorName); i >= 0 {
		p.cursor = i
		return
	}
	if p.cursorName == "" {
		return
	}
	// The row the cursor was on is gone: keep it as it was last seen.
	var last row
	found := false
	for _, r := range prev {
		if r.Name == p.cursorName {
			last, found = r, true
			break
		}
	}
	if !found {
		return
	}
	if last.Inode != 0 && p.renaming[last.Inode] {
		if i := slices.IndexFunc(p.list, func(r row) bool { return r.Inode == last.Inode }); i >= 0 {
			delete(p.renaming, last.Inode)
			p.cursor, p.cursorName = i, p.list[i].Name
			return
		}
	}
	last.gone = true
	p.gone = &last
	p.goneAt = min(p.cursor, len(p.list))
	p.cursor = p.goneAt
}

// markFresh makes stand out the rows of list that prev did not have, or
// had otherwise: another kind, size or time.
func (p *tab) markFresh(prev []row, now time.Time) {
	was := make(map[string]model.Entry, len(prev))
	for _, r := range prev {
		was[r.Name] = r.Entry
	}
	if p.fresh == nil {
		p.fresh = map[string]time.Time{}
	}
	for _, r := range p.list {
		o, ok := was[r.Name]
		if !ok || o.Kind != r.Kind || o.Size != r.Size || !o.ModTime.Equal(r.ModTime) {
			p.fresh[r.Name] = now.Add(freshFor)
		}
	}
}

// dropMarks takes away the marks of names list does not have: gone from
// the directory, or hidden. A file not shown is not acted on. It returns
// how many it took away.
func (p *tab) dropMarks() int {
	n := 0
	for name := range p.marks {
		if p.index(name) < 0 {
			delete(p.marks, name)
			n++
		}
	}
	return n
}

// index is where the entry named n is in list, -1 when it is not there.
func (p *tab) index(n string) int {
	return slices.IndexFunc(p.list, func(r row) bool { return r.Name == n })
}

// shown are the entries a tab shows: all but the files this run is
// writing under a temporary name. A file this run kept under the name of
// one replaced is shown, as the job told of it.
func (p *tab) shown(es []model.Entry) []model.Entry {
	if p.run == "" {
		return es
	}
	mine := engine.TempPrefix + p.run + "-"
	return slices.DeleteFunc(slices.Clone(es), func(e model.Entry) bool { return strings.HasPrefix(e.Name, mine) })
}

// rowsOf are entries as rows, in the order of es (see arrange).
func rowsOf(es []model.Entry) []row {
	rs := make([]row, len(es))
	for i, e := range es {
		rs[i] = row{Entry: e, disp: name.Display(e.Name), left: leftByBB(e.Name)}
	}
	return rs
}

// marked are the rows marked, in the order shown.
func (p *tab) marked() []row {
	var rs []row
	for _, r := range p.list {
		if p.marks[r.Name] {
			rs = append(rs, r)
		}
	}
	return rs
}

// scrollInto moves top so that the cursor is among the room rows drawn.
func (p *tab) scrollInto(room int) {
	n, cur := p.lines(), p.line(p.cursor)
	if room <= 0 {
		return
	}
	p.top = max(0, min(p.top, n-room))
	p.top = min(p.top, cur)
	if cur >= p.top+room {
		p.top = cur - room + 1
	}
}
