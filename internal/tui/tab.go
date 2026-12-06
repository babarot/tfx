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
	// dir is the directory the entry is in: the tab's, or one open in its
	// tree, depth levels under the tab's.
	dir   string
	depth int
	// loading marks the row under a directory open in a tree that is
	// still being read. Like the parent row, it is not an entry: it has no
	// name, and nothing that acts on the row under the cursor acts on it.
	loading bool
}

// path is where the entry is on the disk; "" for a loading row, which is
// none.
func (r row) path() string {
	if r.loading {
		return ""
	}
	return filepath.Join(r.dir, r.Name)
}

// listing is a directory a tab shows, as the engine last sent it: the
// tab's own, or one open in its tree. Each has a view of the engine of its
// own, and drops the results of any other open.
type listing struct {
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
	// list those of them shown, in the tab's order.
	all  []row
	list []row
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

// tab is a directory a pane shows: its rows, the cursor and the marks.
// A pane has tabs, and shows one of them at a time. In a tree, the
// directories open under it are listings of their own.
type tab struct {
	listing
	// eng is the engine the tab opens and forgets its views with.
	eng Engine
	// gone, when set, is shown at goneAt among the rows of the directory
	// goneDir.
	gone    *row
	goneDir string
	goneAt  int
	// sort is the order of list, and showHidden says it has the hidden
	// files: the tab's own, kept as it opens other directories. tree says
	// the tab shows its directory as a tree.
	sort       Sort
	showHidden bool
	tree       bool
	// opened are the directories open in the tree, by path.
	opened map[string]*listing
	// cursor is the index of the row under the cursor, and cursorName and
	// cursorDir its name on the disk and its directory. -1 is the parent
	// row, which is not an entry: no row is under the cursor there, so
	// nothing that acts on the row under the cursor can act on the parent
	// directory. On a loading row, cursorName is "" and cursorDir the
	// directory being read.
	cursor     int
	cursorName string
	cursorDir  string
	// touched is false until the user moves the cursor in this directory:
	// until then the cursor keeps its row, not its name, so that rows
	// coming in do not move it.
	touched bool
	// top is the first line drawn (see line).
	top int
	// marks are the paths marked.
	marks map[string]bool
	// back is the name the cursor goes to once the directory is read: the
	// directory just left, when going up. from is the directory to go back
	// to if the open fails; "" when there is none to go back to.
	back string
	from string
	// renaming are the inodes of files being renamed in this directory or
	// one open under it: when the cursor's name goes, a row of its
	// directory with its inode is the same file under its new name, and
	// the cursor goes with it. A mark goes when the rename fails, when a
	// listing has the inode under the cursor's new name, or when the tab
	// opens another directory; it is not kept longer, since an inode freed
	// and used again by a new file is not the file the cursor was on.
	renaming map[uint64]bool
	// run is the run's ID: the files this run is writing are not shown.
	run string
	// seek is the path of the entry the finder chose, which the cursor
	// goes to once its row shows; "" when there is none.
	seek string
}

// freshFor is how long a row that came or changed stands out.
const freshFor = 3 * time.Second

// isFresh says the row named n of the listing stands out at now.
func (d *listing) isFresh(n string, now time.Time) bool { return d.fresh[n].After(now) }

// freshUntil is the soonest a row stops standing out after now; zero when
// none stands out.
func (p *tab) freshUntil(now time.Time) time.Time {
	var due time.Time
	for _, d := range p.listings() {
		for n, until := range d.fresh {
			if !until.After(now) {
				delete(d.fresh, n)
				continue
			}
			if due.IsZero() || until.Before(due) {
				due = until
			}
		}
	}
	return due
}

func newTab(v engine.View) *tab {
	return &tab{listing: listing{view: v}, marks: map[string]bool{}, renaming: map[uint64]bool{}, opened: map[string]*listing{}}
}

// listings are the tab's own listing and those open in its tree.
func (p *tab) listings() []*listing {
	ds := []*listing{&p.listing}
	for _, d := range p.opened {
		ds = append(ds, d)
	}
	return ds
}

// listingAt is the listing of dir: the tab's own, or one open in its
// tree; nil when the tab does not show dir.
func (p *tab) listingAt(dir string) *listing {
	if dir == p.path {
		return &p.listing
	}
	return p.opened[dir]
}

// dirRows are the rows of d shown, the gone one among them.
func (p *tab) dirRows(d *listing) []row {
	if p.gone == nil || p.goneDir != d.path {
		return d.list
	}
	at := min(p.goneAt, len(d.list))
	rs := make([]row, 0, len(d.list)+1)
	rs = append(rs, d.list[:at]...)
	rs = append(rs, *p.gone)
	return append(rs, d.list[at:]...)
}

// rows are the rows shown, the gone one among them: in a tree, each open
// directory's under its row, or a loading row while it is read.
func (p *tab) rows() []row {
	if !p.tree {
		return p.dirRows(&p.listing)
	}
	var out []row
	p.flatten(&p.listing, 0, &out)
	return out
}

func (p *tab) flatten(d *listing, depth int, out *[]row) {
	for _, r := range p.dirRows(d) {
		r.depth = depth
		*out = append(*out, r)
		c := p.openAt(r)
		switch {
		case c == nil:
		case !c.loaded:
			*out = append(*out, row{dir: c.path, depth: depth + 1, loading: true})
		default:
			p.flatten(c, depth+1, out)
		}
	}
}

// openAt is the listing open in the tree under r, nil when r is no
// directory open there.
func (p *tab) openAt(r row) *listing {
	if !p.tree || r.gone || r.loading || r.Kind != model.KindDir {
		return nil
	}
	return p.opened[r.path()]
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
	p.cursor, p.cursorName, p.cursorDir = -1, "", ""
}

// current is the row under the cursor; none on the parent row and on a
// loading row, which are not entries.
func (p *tab) current() (row, bool) {
	rs := p.rows()
	if p.cursor < 0 || p.cursor >= len(rs) || rs[p.cursor].loading {
		return row{}, false
	}
	return rs[p.cursor], true
}

// syncCursor takes the name and the directory of the row under the
// cursor.
func (p *tab) syncCursor() {
	p.cursorName, p.cursorDir = "", ""
	if rs := p.rows(); p.cursor >= 0 && p.cursor < len(rs) {
		p.cursorName, p.cursorDir = rs[p.cursor].Name, rs[p.cursor].dir
	}
}

// goneIndex is where the gone row is among rs, -1 when there is none.
func goneIndex(rs []row) int {
	return slices.IndexFunc(rs, func(r row) bool { return r.gone })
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
	rs := p.rows()
	n := len(rs)
	if n == 0 {
		p.cursor, p.cursorName, p.cursorDir = p.low(), "", ""
		return
	}
	i = max(p.low(), min(i, n-1))
	if g := goneIndex(rs); g >= 0 && i != g {
		if i > g {
			i--
		}
		p.gone = nil
	}
	p.cursor = i
	p.syncCursor()
}

// placeCursor puts the cursor back on its row after the rows changed: the
// gone row, or the row of its name in its directory. Off a loading row
// that went, it goes to the first row read under it, or to its
// directory's row. Where its row is not found, it keeps its index.
func (p *tab) placeCursor() {
	rs := p.rows()
	if g := goneIndex(rs); g >= 0 {
		p.cursor = g
		return
	}
	if p.cursorName == "" && p.cursorDir == "" {
		return
	}
	if i := slices.IndexFunc(rs, func(r row) bool { return r.dir == p.cursorDir && r.Name == p.cursorName }); i >= 0 {
		p.cursor = i
		return
	}
	if p.cursorName != "" {
		return
	}
	if i := slices.IndexFunc(rs, func(r row) bool { return r.dir == p.cursorDir }); i >= 0 {
		p.cursor = i
		return
	}
	if i := slices.IndexFunc(rs, func(r row) bool { return r.path() == p.cursorDir }); i >= 0 {
		p.cursor = i
	}
}

// settleCursor keeps the cursor among the rows, and takes the name of the
// row it is on.
func (p *tab) settleCursor() {
	p.cursor = max(p.low(), min(p.cursor, len(p.rows())-1))
	p.syncCursor()
}

// open starts showing dir: rows come with the engine's result. back is
// the name to put the cursor on then, from the directory to go back to if
// dir cannot be read. The directories open in the tree are folded.
func (p *tab) open(eng Engine, dir, back, from string) {
	p.eng = eng
	p.closeAll()
	p.path = filepath.Clean(dir)
	p.gen = eng.Open(p.view, p.path)
	p.loaded, p.err, p.partial = false, nil, false
	p.all, p.list, p.gone, p.goneDir = nil, nil, nil, ""
	p.cursor, p.cursorName, p.cursorDir, p.touched, p.top = 0, "", "", false, 0
	p.marks = map[string]bool{}
	p.renaming = map[uint64]bool{}
	p.fresh, p.listed = map[string]time.Time{}, false
	p.reshown = false
	p.back, p.from = back, from
	p.seek = ""
}

// show reads the tab again as it is shown, keeping what it had: the rows
// until the listing comes, the cursor, the marks, and the directories open
// in its tree, each read again. A tab never read is opened again.
func (p *tab) show(eng Engine) {
	p.eng = eng
	if !p.loaded {
		p.open(eng, p.path, p.back, p.from)
		return
	}
	p.gen = eng.Open(p.view, p.path)
	p.reshown = true
	for _, d := range p.opened {
		d.gen = eng.Open(d.view, d.path)
		d.reshown = true
	}
	// The cursor goes with its name, not its row, when the listing comes:
	// what came while the tab was hidden is not to move it to another file.
	if p.cursorName != "" || p.cursorDir != "" {
		p.touched = true
	}
}

// hide is done as the tab stops being shown. The directories open in its
// tree stop being read, and are kept, rows and all, to be read again when
// it is shown. It forgets the files being renamed: a hidden tab gets no
// listing to see them by, and an inode kept long may be another file's by
// the time it is shown.
func (p *tab) hide() {
	if p.eng != nil {
		for _, d := range p.opened {
			p.eng.Forget(d.view)
		}
	}
	clear(p.renaming)
}

// stillReading says the tab, or a directory open in its tree, was shown
// again and is not read whole yet.
func (p *tab) stillReading() bool {
	for _, d := range p.listings() {
		if d.reshown {
			return true
		}
	}
	return false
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
		p.closeAll()
		p.all, p.list, p.gone, p.listed = nil, nil, nil, false
		p.cursor, p.cursorName, p.cursorDir = p.low(), "", ""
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
	p.take(&p.listing, ev.Listing)
	p.foldReplaced(&p.listing, prev)
	p.dropMarks()
	if settled {
		p.markFresh(&p.listing, prev, now)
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
	case !p.touched && !p.sort.byAttributes() && p.gone == nil && len(p.opened) == 0:
		// The cursor keeps its row. In an order by size or time it
		// follows its file instead, as a moved one does: a listing that
		// fills in the sizes and times of names sent first, or a poll that
		// sees one change, moves rows there. A gone row, which such an
		// order may have left under an untouched cursor before the order
		// was changed, stays until the cursor leaves it.
	default:
		p.follow(&p.listing, prev)
	}
	p.settleCursor()
	return true, nil
}

// applyOpen takes a result of the engine for d, a directory open in the
// tree. It reports false when the result belongs to an open left since,
// and the error of a read that failed: d is then folded, with the marks
// in it, and the caller tells why.
func (p *tab) applyOpen(d *listing, ev engine.Event, now time.Time) (ok bool, failed error) {
	if ev.Gen != d.gen {
		return false, nil
	}
	if d.reshown && ev.Err == nil && ev.Listing.Partial {
		return true, nil
	}
	d.reshown = false
	if ev.Err != nil {
		p.fold(d.path)
		p.placeCursor()
		p.settleCursor()
		return true, ev.Err
	}
	settled := d.listed && !d.partial
	d.loaded = true
	d.vol = ev.Listing.Volume
	d.partial = ev.Listing.Partial
	prev := d.list
	p.take(d, ev.Listing)
	p.foldReplaced(d, prev)
	p.dropMarks()
	if settled {
		p.markFresh(d, prev, now)
	}
	d.listed = true
	p.follow(d, prev)
	p.settleCursor()
	return true, nil
}

// take makes the rows of d from a listing of it.
func (p *tab) take(d *listing, l model.Listing) {
	d.all = rowsOf(p.shown(l.Entries))
	for i := range d.all {
		d.all[i].dir = d.path
		d.all[i].pending = l.Partial
	}
	d.list = arrange(d.all, p.sort, p.showHidden)
}

// foldReplaced folds the directories open under rows of d that the
// listing just taken no longer has as the same directory: gone, of
// another kind, or of another inode, where both inodes are known (names
// sent first, and the rows of a zip, have none). A directory open by its
// path is not told when another takes its place, and its rows would then
// stand for files of the new one.
func (p *tab) foldReplaced(d *listing, prev []row) {
	if len(p.opened) == 0 {
		return
	}
	now := make(map[string]row, len(d.list))
	for _, r := range d.list {
		now[r.Name] = r
	}
	for _, r := range prev {
		if p.opened[r.path()] == nil {
			continue
		}
		n, ok := now[r.Name]
		if !ok || n.Kind != model.KindDir || r.Inode != 0 && n.Inode != 0 && r.Inode != n.Inode {
			p.fold(r.path())
		}
	}
}

// fold closes dir in the tree, with every directory open under it, and
// takes away the marks in them and the gone row there. A cursor in it
// goes to dir's row.
func (p *tab) fold(dir string) {
	for path, d := range p.opened {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			p.eng.Forget(d.view)
			delete(p.opened, path)
		}
	}
	if p.gone != nil && inside(p.goneDir, dir) {
		p.gone = nil
	}
	if inside(p.cursorDir, dir) {
		p.cursorDir, p.cursorName = filepath.Dir(dir), filepath.Base(dir)
	}
	p.dropMarks()
}

// closeAll closes every directory open in the tree.
func (p *tab) closeAll() {
	for path, d := range p.opened {
		p.eng.Forget(d.view)
		delete(p.opened, path)
	}
}

// prune folds the directories open in the tree whose rows are no longer
// shown, as when they are hidden now, or whose directory is not shown.
func (p *tab) prune() {
	for changed := true; changed; {
		changed = false
		for path := range p.opened {
			if !p.tree || !p.shows(path) {
				p.fold(path)
				changed = true
				break
			}
		}
	}
}

// shows says the row of the directory at path is shown: in the tab's
// directory, or in a directory open in the tree.
func (p *tab) shows(path string) bool {
	parent := p.listingAt(filepath.Dir(path))
	if parent == nil {
		return false
	}
	i := parent.index(filepath.Base(path))
	return i >= 0 && parent.list[i].Kind == model.KindDir
}

// inside reports whether path is dir or under it.
func inside(path, dir string) bool {
	return path != "" && (path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/"))
}

// follow keeps the cursor on the name it was on after a listing of d
// came; prev are d's rows before. When the name was in d and is gone, its
// row, as prev had it, stays where it was, marked gone, with the cursor on
// it.
//
// A gone row whose name comes back is no longer gone: the cursor stays on
// it as the file it was on.
func (p *tab) follow(d *listing, prev []row) {
	if p.gone != nil && p.goneDir == d.path && d.index(p.gone.Name) >= 0 {
		p.gone = nil
	}
	if p.gone != nil {
		if p.goneDir == d.path {
			p.goneAt = min(p.goneAt, len(d.list))
		}
		p.placeCursor()
		return
	}
	if p.cursorDir != d.path || p.cursorName == "" || d.index(p.cursorName) >= 0 {
		p.placeCursor()
		return
	}
	// The row the cursor was on is gone: keep it as it was last seen.
	at := slices.IndexFunc(prev, func(r row) bool { return r.Name == p.cursorName })
	if at < 0 {
		return
	}
	last := prev[at]
	if last.Inode != 0 && p.renaming[last.Inode] {
		if i := slices.IndexFunc(d.list, func(r row) bool { return r.Inode == last.Inode }); i >= 0 {
			delete(p.renaming, last.Inode)
			p.cursorName = d.list[i].Name
			p.placeCursor()
			return
		}
	}
	last.gone = true
	p.gone, p.goneDir, p.goneAt = &last, d.path, min(at, len(d.list))
	p.placeCursor()
}

// markFresh makes stand out the rows of d's list that prev did not have,
// or had otherwise: another kind, size or time.
func (p *tab) markFresh(d *listing, prev []row, now time.Time) {
	was := make(map[string]model.Entry, len(prev))
	for _, r := range prev {
		was[r.Name] = r.Entry
	}
	if d.fresh == nil {
		d.fresh = map[string]time.Time{}
	}
	for _, r := range d.list {
		o, ok := was[r.Name]
		if !ok || o.Kind != r.Kind || o.Size != r.Size || !o.ModTime.Equal(r.ModTime) {
			d.fresh[r.Name] = now.Add(freshFor)
		}
	}
}

// isFreshRow says r stands out at now.
func (p *tab) isFreshRow(r row, now time.Time) bool {
	d := p.listingAt(r.dir)
	return d != nil && d.isFresh(r.Name, now)
}

// dropMarks takes away the marks of paths not among the rows shown: gone
// from the directory, hidden, or in a directory folded. A file not shown
// is not acted on. It returns how many it took away.
func (p *tab) dropMarks() int {
	if len(p.marks) == 0 {
		return 0
	}
	shown := map[string]bool{}
	for _, r := range p.rows() {
		if !r.gone && !r.loading {
			shown[r.path()] = true
		}
	}
	n := 0
	for path := range p.marks {
		if !shown[path] {
			delete(p.marks, path)
			n++
		}
	}
	return n
}

// index is where the entry named n is in list, -1 when it is not there.
func (d *listing) index(n string) int {
	return slices.IndexFunc(d.list, func(r row) bool { return r.Name == n })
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
	if len(p.marks) == 0 {
		return nil
	}
	for _, r := range p.rows() {
		if !r.gone && !r.loading && p.marks[r.path()] {
			rs = append(rs, r)
		}
	}
	return rs
}

// isMarked says r is marked.
func (p *tab) isMarked(r row) bool { return !r.loading && p.marks[r.path()] }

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
