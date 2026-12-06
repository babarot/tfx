package tui

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/model"
)

// Each tab lists its directory in an order of its own, with the hidden
// files or without: the config file sets how a new tab starts, and keys
// change the tab shown. The rows are arranged again from the last listing,
// with no read of the disk.

// Sort is the order of a tab's rows.
type Sort struct {
	// By is what the rows are ordered by: one of SortOrders.
	By string
	// Reverse turns the order around. Directories stay first.
	Reverse bool
	// DirsFirst lists the directories before the files.
	DirsFirst bool
}

// What a tab's rows are ordered by. Rows that are the same by it go by
// name.
const (
	// SortName is by the shown name, without regard to case.
	SortName = "name"
	// SortModified is the newest first.
	SortModified = "modified"
	// SortSize is the largest first.
	SortSize = "size"
	// SortExtension is by the extension, without regard to case: names
	// without one first.
	SortExtension = "extension"
)

// byAttributes reports whether s orders by what a listing may fill in or
// change for a name that stays: its size or its time. Rows then move
// without any name coming or going.
func (s Sort) byAttributes() bool { return s.By == SortModified || s.By == SortSize }

// SortOrders are the orders, as the sort popup lists them.
var SortOrders = []string{SortName, SortModified, SortSize, SortExtension}

// DefaultSort is the order of tfx's own default. The bottom edge of a
// pane says how a tab lists otherwise (see orderLabel).
var DefaultSort = Sort{By: SortName, DirsFirst: true}

// hiddenName reports whether a row is hidden unless the hidden files are
// shown: its name starts with a dot. A file a stopped tfx left is never
// hidden: it may hold the only copy of a file an overwrite was replacing,
// and the user is to see it and decide what to do with it.
func hiddenName(r row) bool { return strings.HasPrefix(r.Name, ".") && !r.left }

// arrange are the rows of rs a tab shows, in its order: without the
// hidden ones unless showHidden.
func arrange(rs []row, s Sort, showHidden bool) []row {
	out := make([]row, 0, len(rs))
	for _, r := range rs {
		if showHidden || !hiddenName(r) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b row) int {
		if s.DirsFirst {
			if ad, bd := a.Kind == model.KindDir, b.Kind == model.KindDir; ad != bd {
				if ad {
					return -1
				}
				return 1
			}
		}
		c := compareBy(s.By, a, b)
		if s.Reverse {
			return -c
		}
		return c
	})
	return out
}

// compareBy compares a and b by what by names, then by name.
func compareBy(by string, a, b row) int {
	var c int
	switch by {
	case SortModified:
		c = b.ModTime.Compare(a.ModTime)
	case SortSize:
		c = cmp.Compare(b.Size, a.Size)
	case SortExtension:
		c = cmp.Compare(extension(a.disp), extension(b.disp))
	}
	if c != 0 {
		return c
	}
	if c := cmp.Compare(strings.ToLower(a.disp), strings.ToLower(b.disp)); c != 0 {
		return c
	}
	return cmp.Compare(a.Name, b.Name)
}

// extension is the extension of a shown name, in lower case, without its
// dot: "" for none, as for a name whose only dot leads it (".profile").
func extension(n string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimLeft(n, ".")), "."))
}

// setUp gives a new tab what the settings say of every tab.
func (m *Model) setUp(p *tab) {
	p.eng = m.eng
	p.run = m.set.Run
	p.sort = m.set.Sort
	p.showHidden = m.set.ShowHidden
	p.tree = m.set.Tree
}

// rearrange lists p's rows again after its order or its hidden files
// changed, in every directory it shows. The cursor stays on its file, or,
// when that is now hidden, where it was; the marks of rows now hidden go,
// and so do the directories open in the tree whose rows are now hidden.
// It returns how many marks went.
func (p *tab) rearrange() int {
	for _, d := range p.listings() {
		d.list = arrange(d.all, p.sort, p.showHidden)
	}
	before := len(p.marks)
	p.prune()
	p.dropMarks()
	dropped := before - len(p.marks)
	if !p.loaded {
		return dropped
	}
	if p.gone != nil {
		if d := p.listingAt(p.goneDir); d != nil {
			p.goneAt = min(p.goneAt, len(d.list))
		}
		p.placeCursor()
		return dropped
	}
	if p.cursor < 0 {
		// The parent row is not a row of the list.
		return dropped
	}
	p.placeCursor()
	p.settleCursor()
	return dropped
}

// toggleHidden shows or hides the hidden files in p.
func (m *Model) toggleHidden(p *tab) {
	p.showHidden = !p.showHidden
	dropped := p.rearrange()
	said := "hidden files hidden"
	if p.showHidden {
		said = "hidden files shown"
	}
	if dropped > 0 {
		said += "; unmarked " + plural(dropped, "file") + " among them"
	}
	m.line.Say(m.now(), said)
}

// sortBy sets p's order to s.
func (m *Model) sortBy(p *tab, s Sort) {
	p.sort = s
	p.rearrange()
	said := "sorted by " + s.By
	if s.Reverse {
		said += ", reversed"
	}
	if !s.DirsFirst {
		said += ", directories among the files"
	}
	m.line.Say(m.now(), said)
}

// orderLabel is what the bottom edge of a pane says of how p lists its
// directory where that is not tfx's default: the order, with an arrow up
// when it is turned around, directories among the files, the hidden files
// shown, and the tree. It is "" when p lists as by default.
func orderLabel(p *tab) string {
	var parts []string
	if p.sort.By != DefaultSort.By || p.sort.Reverse != DefaultSort.Reverse {
		arrow := " ↓"
		if p.sort.Reverse {
			arrow = " ↑"
		}
		parts = append(parts, p.sort.By+arrow)
	}
	if p.sort.DirsFirst != DefaultSort.DirsFirst {
		parts = append(parts, "dirs mixed")
	}
	if p.showHidden {
		parts = append(parts, "hidden shown")
	}
	if p.tree {
		parts = append(parts, "tree")
	}
	return strings.Join(parts, " · ")
}

// sortPopup chooses the order of a tab: an order, or turning it around,
// or directories first or not.
type sortPopup struct {
	pane     *tab
	sel, top int
}

func newSortPopup(p *tab) *sortPopup {
	return &sortPopup{pane: p, sel: max(slices.Index(SortOrders, p.sort.By), 0)}
}

// The words of each order in the sort popup.
var sortWords = map[string]string{
	SortName:      "name",
	SortModified:  "modified (newest first)",
	SortSize:      "size (largest first)",
	SortExtension: "extension",
}

func (s *sortPopup) spec(m *Model) popupSpec {
	p := s.pane
	onOff := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	var items []listItem
	for _, by := range SortOrders {
		note := ""
		if p.sort.By == by {
			note = "●"
		}
		items = append(items, listItem{text: sortWords[by], note: note})
	}
	items = append(items,
		listItem{text: "reverse", note: onOff(p.sort.Reverse)},
		listItem{text: "directories first", note: onOff(p.sort.DirsFirst)})
	return popupSpec{
		title: "sort",
		list:  &popupList{items: items, sel: &s.sel, top: &s.top},
		accept: func() tea.Cmd {
			to := p.sort
			switch n := len(SortOrders); {
			case s.sel < n:
				to.By = SortOrders[s.sel]
			case s.sel == n:
				to.Reverse = !to.Reverse
			default:
				to.DirsFirst = !to.DirsFirst
			}
			m.closePopup()
			m.sortBy(p, to)
			return nil
		},
		acceptWords: "choose",
	}
}
