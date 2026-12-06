package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/policy"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// helpPopup is the ? list: every action with its keys, by where they are
// read, then the fixed keys.
type helpPopup struct{ top int }

func (h *helpPopup) spec(m *Model) popupSpec {
	var body []string
	for _, s := range []struct {
		scope keymap.Scope
		title string
	}{
		{keymap.ScopeGlobal, "anywhere"}, {keymap.ScopeNav, "moving"}, {keymap.ScopePane, "in a pane"},
		{keymap.ScopeViewer, "in the viewer"},
		{keymap.ScopePopup, "in a list"}, {keymap.ScopeInput, "in a text box"},
		{keymap.ScopeConfirm, "asked yes or no"}, {keymap.ScopeConflict, "asked about a file in the way"},
		{keymap.ScopeJobs, "in the jobs"}, {keymap.ScopeDrives, "in the drives"},
	} {
		body = append(body, s.title)
		numbered := numberKeys(m.km)
		for _, a := range m.km.Actions(s.scope) {
			if _, ok := tabNumber(a); ok && numbered {
				// The nine keys of the tabs in a row are one line.
				if a == "tab_1" {
					body = append(body, fmt.Sprintf("  %-14s %s", "1…9", "go to tab"))
				}
				continue
			}
			keys := strings.Join(m.km.Keys(a), " ")
			if keys == "" {
				keys = "(none)"
			}
			body = append(body, fmt.Sprintf("  %-14s %s", keys, m.km.Help(a)))
		}
		body = append(body, "")
	}
	if len(m.set.Actions) > 0 {
		body = append(body, "yours, in a pane")
		for _, a := range m.set.Actions {
			keys := a.Key
			if keys == "" {
				keys = "(none)"
			}
			body = append(body, fmt.Sprintf("  %-14s %s", keys, a.Name))
		}
		body = append(body, "")
	}
	body = append(body, "fixed")
	for _, k := range []string{keymap.Interrupt, keymap.Back} {
		body = append(body, fmt.Sprintf("  %-14s %s", k, keymap.Fixed[k]))
	}
	return popupSpec{title: "keys", body: body, bodyTop: &h.top}
}

// palettePopup runs an action chosen by its words: what is typed narrows
// the list to the actions whose words or name hold its letters in order.
type palettePopup struct {
	text     *input
	sel, top int
}

func newPalette() *palettePopup { return &palettePopup{text: newInput("")} }

// paletteItem is what the palette offers to run.
type paletteItem struct {
	help, words, keys string
	run               func() tea.Cmd
}

// paletteCommands are what the palette offers: the actions read in a pane
// and anywhere, but the palette itself and the moves, then the config
// file's own.
func (m *Model) paletteCommands() []paletteItem {
	var cs []paletteItem
	// Over the viewer, the palette runs what the viewer does.
	scopes, do := []keymap.Scope{keymap.ScopePane, keymap.ScopeGlobal}, m.do
	if m.view != nil {
		scopes, do = []keymap.Scope{keymap.ScopeViewer}, m.viewerDo
	}
	for _, s := range scopes {
		for _, a := range m.km.Actions(s) {
			// A tab is shown by its number with a key; nine lines of the
			// palette would not be used.
			if _, numbered := tabNumber(a); a != "palette" && !numbered {
				cs = append(cs, paletteItem{help: m.km.Help(a), words: m.km.Help(a) + " " + string(a),
					keys: strings.Join(m.km.Keys(a), " "), run: func() tea.Cmd { return do(a) }})
			}
		}
	}
	for _, a := range m.set.Actions {
		if m.view != nil {
			break
		}
		cs = append(cs, paletteItem{help: a.Name, words: a.Name, keys: a.Key, run: func() tea.Cmd { return m.runAction(a) }})
	}
	return cs
}

func (p *palettePopup) spec(m *Model) popupSpec {
	q := strings.ToLower(p.text.String())
	// Those that hold what is typed as it is come first, then those that
	// hold its letters in order.
	var acts []paletteItem
	for _, whole := range []bool{true, false} {
		for _, c := range m.paletteCommands() {
			words := strings.ToLower(c.words)
			if strings.Contains(words, q) == whole && inOrder(words, q) {
				acts = append(acts, c)
			}
		}
	}
	items := make([]listItem, len(acts))
	for i, c := range acts {
		items[i] = listItem{text: c.help, note: c.keys}
	}
	p.sel = max(0, min(p.sel, len(items)-1))
	return popupSpec{
		title: "commands", text: p.text,
		list: &popupList{items: items, sel: &p.sel, top: &p.top},
		accept: func() tea.Cmd {
			if len(acts) == 0 {
				return nil
			}
			m.closePopup()
			return acts[p.sel].run()
		},
		acceptWords: "run",
	}
}

// inOrder reports whether s holds the letters of q in their order.
func inOrder(s, q string) bool {
	for _, r := range q {
		i := strings.IndexRune(s, r)
		if i < 0 {
			return false
		}
		s = s[i+len(string(r)):]
	}
	return true
}

// renamePopup renames the file under the cursor. The name is typed as it
// is shown; left as it was, nothing is renamed.
type renamePopup struct {
	pane *tab
	dir  string
	// from is the name on the disk, shown the shown name it starts with,
	// inode the file's.
	from, shown string
	inode       uint64
	text        *input
	// note says why the name cannot be taken, or that the rename runs.
	note    string
	failed  bool
	running bool
	// hold holds the directory of the file.
	hold dirHold
}

func (r *renamePopup) held() dirHold { return r.hold }

func (r *renamePopup) spec(m *Model) popupSpec {
	return popupSpec{
		title: "rename " + r.shown, wide: true, text: r.text,
		note: r.note, failed: r.failed,
		accept: func() tea.Cmd {
			if r.running {
				return nil
			}
			to := r.text.String()
			if to == r.shown {
				m.closePopup()
				return nil
			}
			if err := policy.CheckName(to); err != nil {
				r.note, r.failed = err.Error(), true
				return nil
			}
			r.note, r.failed, r.running = "renaming…", false, true
			// A directory open in the tree is folded first, with the marks
			// in it: its rows and its views would stand for paths that are
			// no more.
			if path := filepath.Join(r.dir, r.from); r.pane.opened[path] != nil {
				m.foldAt(r.pane, path)
			}
			m.renaming(r, true)
			eng, dir, from := m.eng, r.dir, r.from
			return func() tea.Msg {
				return renamedMsg{popup: r, err: eng.Rename(dir, from, to), to: to}
			}
		},
		acceptWords: "rename",
	}
}

// renamedMsg is the end of a rename.
type renamedMsg struct {
	popup *renamePopup
	to    string
	err   error
}

// renamed takes the end of a rename: the popup closes and the cursor goes
// with the file, or the popup says why and the cursor stays.
func (m *Model) renamed(msg renamedMsg) {
	r := msg.popup
	r.running = false
	open := m.pop == popup(r)
	if msg.err != nil {
		m.renaming(r, false)
		why := renameError(msg.err)
		if open {
			r.note, r.failed = why, true
			return
		}
		m.line.Fail(m.now(), "rename "+r.shown+": "+why)
		return
	}
	if open {
		m.closePopup()
	}
	m.line.Say(m.now(), "renamed "+r.shown+" to "+name.Display(msg.to))
}

// renameError is why a rename failed, in a few words.
func renameError(err error) string {
	switch {
	case errors.Is(err, policy.ErrExists), errors.Is(err, policy.ErrSpelling):
		return err.Error()
	case errors.Is(err, errors.ErrUnsupported):
		return "this volume cannot rename without the risk of replacing a file"
	}
	return readError(err)
}

// rename opens the rename popup for the file under the cursor of p. With
// marks it is not of one file, and acting on the cursor while files are
// marked would act on what was not chosen: it hands the marked files to
// the bulk rename command, or is refused when none is set.
func (m *Model) rename(p *tab) tea.Cmd {
	r, ok := p.current()
	switch {
	case !p.loaded || p.err != nil || !ok || m.stillReading(p):
		return nil
	case len(p.marks) > 0:
		return m.bulkRename(p)
	case r.gone:
		m.line.Refuse(m.now(), r.disp+" is gone")
		return nil
	}
	m.openPopup(&renamePopup{pane: p, dir: r.dir, from: r.Name, shown: r.disp, inode: r.Inode, text: newInput(r.disp), hold: holdDirs(p, nil, r.dir)})
	return nil
}

// renaming tells the panes that show r's directory, as their own or open
// in their tree, that its file is being renamed, or no more, so that a
// cursor on it goes with it.
func (m *Model) renaming(r *renamePopup, on bool) {
	if r.inode == 0 {
		return
	}
	for _, pn := range m.panes {
		p := pn.tab()
		if p.listingAt(r.dir) == nil {
			continue
		}
		if on {
			p.renaming[r.inode] = true
			// A cursor not moved yet keeps its row as rows come; on the
			// file renamed, it is to go with it instead.
			if p.cursorName == r.from && p.cursorDir == r.dir {
				p.touched = true
			}
		} else {
			delete(p.renaming, r.inode)
		}
	}
}

// tabNumber is the number of the tab an action shows: 1 for tab_1.
func tabNumber(a keymap.Action) (int, bool) {
	s, ok := strings.CutPrefix(string(a), "tab_")
	if !ok || len(s) != 1 || s[0] < '1' || s[0] > '9' {
		return 0, false
	}
	return int(s[0] - '0'), true
}

// numberKeys says each tab_N has the key N alone, as by default, so that
// the ? list can write them as one line.
func numberKeys(km keymap.Map) bool {
	for n := 1; n <= 9; n++ {
		ks := km.Keys(keymap.Action(fmt.Sprintf("tab_%d", n)))
		if len(ks) != 1 || ks[0] != fmt.Sprint(n) {
			return false
		}
	}
	return true
}
