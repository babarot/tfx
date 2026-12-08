package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// key handles a key pressed: ctrl+c quits from anywhere; a popup open
// takes every other key; else the key runs the action it is bound to.
func (m *Model) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	m.line.KeyPressed()
	if k == keymap.Interrupt {
		m.log.Debug("quit", "key", k)
		return m.quit()
	}
	if m.pop != nil {
		return m.popupKey(msg)
	}
	if m.logOpen {
		return m.logKey(k)
	}
	if m.view != nil {
		return m.viewerKey(k)
	}
	if m.search != nil {
		return m.searchKey(msg)
	}
	// A key pressed takes the cursor from the entry the finder chose,
	// still to be read: it is not moved there after.
	m.panes[m.active].tab().seek = ""
	for _, s := range []keymap.Scope{keymap.ScopeGlobal, keymap.ScopeNav, keymap.ScopePane} {
		for _, a := range m.km.Actions(s) {
			if m.km.Matches(a, k) {
				return m.do(a)
			}
		}
	}
	for _, a := range m.set.Actions {
		if a.Key == k {
			return m.runAction(a)
		}
	}
	return nil
}

// do runs action on the active pane, from a key or the palette.
func (m *Model) do(a keymap.Action) tea.Cmd {
	p := m.panes[m.active].tab()
	if why, ok := archiveRefusals[a]; ok && inArchive(p.path) {
		m.line.Refuse(m.now(), m.km.Help(a)+": "+why)
		return nil
	}
	switch a {
	case "quit":
		m.log.Debug("quit")
		return m.quit()
	case "jobs":
		m.openPopup(&jobsPopup{})
	case "drives":
		return m.openDrives()
	case "help":
		m.openPopup(&helpPopup{})
	case "palette":
		m.openPopup(newPalette())
	case "up":
		p.moveTo(p.cursor - 1)
	case "down":
		p.moveTo(p.cursor + 1)
	case "top":
		p.moveTo(p.low())
	case "bottom":
		p.moveTo(len(p.rows()) - 1)
	case "page_up":
		p.moveTo(p.cursor - max(m.listRoom()-1, 1))
	case "page_down":
		p.moveTo(p.cursor + max(m.listRoom()-1, 1))
	case "switch_pane":
		m.active = 1 - m.active
	case "open":
		return m.enter(p)
	case "unfold":
		return m.unfold(p)
	case "parent":
		m.parent(p)
	case "fold":
		m.fold(p)
	case "toggle_tree":
		m.toggleTree(p)
	case "mark":
		if r, ok := p.current(); ok && !r.gone {
			if path := r.path(); p.marks[path] {
				delete(p.marks, path)
			} else {
				p.marks[path] = true
			}
			p.moveTo(p.cursor + 1)
		}
	case "search":
		m.startSearch()
	case "search_next":
		m.searchNext()
	case "finder":
		m.openFinder(p)
	case "toggle_hidden":
		m.toggleHidden(p)
	case "sort":
		m.openPopup(newSortPopup(p))
	case "toggle_log":
		m.toggleLog()
	case "preview":
		m.preview.on = !m.preview.on
		if !m.preview.on {
			if m.preview.cancel != nil {
				m.preview.cancel()
			}
			m.preview.gen++
			m.preview.want, m.preview.cur, m.preview.cancel = "", nil, nil
		}
	case "retry":
		m.retry(p)
	case "rename":
		return m.rename(p)
	case "copy":
		m.transfer(p, engine.JobCopy)
	case "move":
		m.transfer(p, engine.JobMove)
	case "trash":
		m.trash(p)
	case "delete":
		m.delete(p)
	case "mkdir":
		m.mkdir(p)
	case "edit":
		return m.edit(p)
	case "open_app":
		return m.openApp(p)
	case "quick_look":
		return m.quickLook(p)
	case "copy_path":
		return m.copyPath(p)
	case "extract":
		m.extract(p)
	default:
		if !m.tabAction(string(a)) {
			m.line.Refuse(m.now(), m.km.Help(a)+": not yet")
		}
	}
	return nil
}

// enter opens the directory under the cursor, or the one a symbolic link
// under it points to: the engine says so when it is not one, and the pane
// goes back. In a tree, the directory becomes the tab's, wherever it is
// open in it.
func (m *Model) enter(p *tab) tea.Cmd {
	if p.cursor == -1 && p.hasParent() {
		m.parent(p)
		return nil
	}
	r, ok := p.current()
	if !ok || r.gone {
		return nil
	}
	switch r.Kind {
	case model.KindDir, model.KindSymlink:
		m.log.Debug("enter", logging.KeyDir, r.path())
		p.open(m.eng, r.path(), "", p.path)
	case model.KindFile:
		if model.IsZip(r.Name) && !inArchive(p.path) {
			m.log.Debug("enter", logging.KeyDir, r.path()+model.ArchiveMark)
			p.open(m.eng, r.path()+model.ArchiveMark, "", p.path)
			return nil
		}
		return m.openViewer(r.path(), r.Size, r.pending)
	default:
		m.line.Refuse(m.now(), r.disp+" is a device, a socket or a pipe: it cannot be shown")
	}
	return nil
}

// parent opens the directory above p's, with the cursor on the one left.
func (m *Model) parent(p *tab) {
	up := parentOf(p.path)
	if up == "" {
		return
	}
	// From the top of a zip, the cursor goes back onto the zip.
	p.open(m.eng, up, strings.TrimSuffix(filepath.Base(p.path), model.ArchiveMark), p.path)
}

// listRoom is how many rows a pane shows at the current size.
func (m *Model) listRoom() int {
	return max(m.paneHeight()-3, 0)
}

// bodyHeight is how many rows the panes take, frames included.
func (m *Model) bodyHeight() int {
	return max(m.height-2-m.logHeight(), 0)
}

// logHeight is how many rows the log area takes, its frame included: none
// while it is hidden, and none on a short terminal.
func (m *Model) logHeight() int {
	if rows := m.logRows(); rows > 0 && m.height >= logMinHeight {
		return rows + 2
	}
	return 0
}

// logRows is how many records the log area shows while it is shown, room
// given: as many as the settings say, or its share of the screen when they
// say none or start it hidden.
func (m *Model) logRows() int {
	switch {
	case !m.logShown:
		return 0
	case m.set.LogRows > 0:
		return m.set.LogRows
	}
	return max(int(float64(m.height-2)*logShare+0.5)-2, minLogRows)
}

// toggleLog shows or hides the log area.
func (m *Model) toggleLog() {
	m.logShown = !m.logShown
	if m.logShown && m.height < logMinHeight {
		m.line.Say(m.now(), fmt.Sprintf("the log area shows on a terminal of %d rows or more", logMinHeight))
	}
}
