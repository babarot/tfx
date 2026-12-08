package tui

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
)

// The list of volumes, which the drives key opens: the volumes mounted, as
// the mount table holds them, by kind (this machine's disk, other disks,
// the network), then the places, directories kept to go to. The cursor
// starts on the volume of the active pane. Choosing one moves the pane's
// tab there; new_tab opens a tab there instead.

// mountsMsg is the mount table as read for the list of volumes.
type mountsMsg struct {
	vols []model.Volume
	err  error
}

// placesMsg says the places were kept, or why not.
type placesMsg struct{ err error }

// drivesPopup is the list of volumes. vols are the volumes it shows, read
// once as it opens; read says they came.
type drivesPopup struct {
	sel, top int
	vols     []model.Volume
	read     bool
}

// driveRow is a row of the list of volumes: a heading, a volume or a place.
type driveRow struct {
	head  string
	vol   *model.Volume
	place string
}

// openDrives opens the list of volumes and reads the mount table for it,
// away from the screen: the table is the kernel's, and no mount is asked.
func (m *Model) openDrives() tea.Cmd {
	m.openPopup(&drivesPopup{})
	eng := m.eng
	return func() tea.Msg {
		vs, err := eng.Mounts()
		return mountsMsg{vols: vs, err: err}
	}
}

// mountsRead takes the mount table into the list of volumes, if it is
// still open, and puts the cursor on the volume of the active pane.
func (m *Model) mountsRead(msg mountsMsg) {
	p, ok := m.pop.(*drivesPopup)
	if !ok || p.read {
		return
	}
	p.read = true
	if msg.err != nil {
		m.log.Warn("the mount table was not read", logging.KeyErr, msg.err.Error())
		m.fail("drives: the mounts could not be read: " + msg.err.Error())
	}
	p.vols = shownVolumes(msg.vols)
	rows := m.driveRows(p)
	here := volumeAt(p.vols, m.panes[m.active].tab().path)
	for i, r := range rows {
		if r.vol != nil && r.vol == here {
			p.sel = i
			return
		}
	}
	p.sel = 0
}

// The kinds of volumes, in the order the list shows them.
const (
	driveThisMachine = iota
	driveOtherDisk
	driveNetwork
)

// driveKinds are the headings of the kinds.
var driveKinds = []string{"this machine", "other disks", "network"}

// shownVolumes are the volumes of vols the list shows, those not hidden,
// by kind, then by mount point.
func shownVolumes(vols []model.Volume) []model.Volume {
	var out []model.Volume
	for _, v := range vols {
		if !v.Hidden {
			out = append(out, v)
		}
	}
	root := ""
	for _, v := range out {
		if v.MountPoint == "/" {
			root = v.Disk
		}
	}
	slices.SortStableFunc(out, func(a, b model.Volume) int {
		if ka, kb := driveKind(a, root), driveKind(b, root); ka != kb {
			return ka - kb
		}
		return strings.Compare(a.MountPoint, b.MountPoint)
	})
	return out
}

// driveKind is the kind of v, root the disk / is on: a volume on that disk
// is this machine's, another disk's volume is another disk's, and one
// reached over the network is the network's.
func driveKind(v model.Volume, root string) int {
	switch {
	case v.Network:
		return driveNetwork
	case v.MountPoint == "/" || root != "" && v.Disk == root:
		return driveThisMachine
	}
	return driveOtherDisk
}

// volumeAt is the volume of vols whose mount point holds path and is the
// longest, or nil: a path on a volume the list does not show is on the
// one shown that holds it, as a home directory is on /.
func volumeAt(vols []model.Volume, path string) *model.Volume {
	var best *model.Volume
	for i, v := range vols {
		if holds(v.MountPoint, path) && (best == nil || len(v.MountPoint) > len(best.MountPoint)) {
			best = &vols[i]
		}
	}
	return best
}

// holds says whether the directory dir holds path, or is it.
func holds(dir, path string) bool {
	return dir == "/" || path == dir || strings.HasPrefix(path, dir+"/")
}

// driveRows are the rows of the list: each kind of volume under its
// heading, then the places under theirs.
func (m *Model) driveRows(p *drivesPopup) []driveRow {
	var rows []driveRow
	root := ""
	for _, v := range p.vols {
		if v.MountPoint == "/" {
			root = v.Disk
		}
	}
	kind := -1
	for i := range p.vols {
		v := &p.vols[i]
		if k := driveKind(*v, root); k != kind {
			kind = k
			rows = append(rows, driveRow{head: driveKinds[k]})
		}
		rows = append(rows, driveRow{vol: v})
	}
	rows = append(rows, driveRow{head: "places"})
	for _, pl := range m.places {
		rows = append(rows, driveRow{place: pl})
	}
	if len(m.places) == 0 {
		if keys := m.km.Keys("add_place"); len(keys) > 0 {
			rows = append(rows, driveRow{head: "  none yet; " + keys[0] + " adds the directory of the active pane"})
		}
	}
	return rows
}

func (p *drivesPopup) spec(m *Model) popupSpec {
	if !p.read {
		return popupSpec{title: "drives", wide: true, body: []string{"reading…"}, bodyTop: &p.top}
	}
	rows := m.driveRows(p)
	items := make([]listItem, len(rows))
	for i, r := range rows {
		if r.head != "" {
			items[i] = listItem{text: r.head, head: true}
			continue
		}
		items[i] = listItem{draw: m.driveItem(p, r)}
	}
	list := &popupList{items: items, sel: &p.sel, top: &p.top}
	p.sel = list.near(p.sel, 1)
	sp := popupSpec{title: "drives", wide: true, list: list}
	r := rows[p.sel]
	dir := r.place
	if r.vol != nil {
		dir = r.vol.MountPoint
	}
	if dir != "" {
		sp.accept = func() tea.Cmd { m.goToDrive(dir, false); return nil }
		sp.acceptWords = "go"
		sp.keys = append(sp.keys, popupKey{"new_tab", "new tab", func() tea.Cmd { m.goToDrive(dir, true); return nil }})
	}
	here := m.panes[m.active].tab().path
	if !inArchive(here) && !slices.Contains(m.places, here) {
		sp.keys = append(sp.keys, popupKey{"add_place", "add here", func() tea.Cmd { return m.addPlace(p, here) }})
	}
	if r.place != "" {
		sp.keys = append(sp.keys, popupKey{"remove_place", "remove", func() tea.Cmd { return m.removePlace(r.place) }})
	}
	return sp
}

// The widths of the columns of the list of volumes: the file system, the
// bar of what is used, how much is free, and which panes are there.
const (
	driveFSWidth   = 8  // " macfuse"
	driveBarWidth  = 10 // the bar alone
	driveCapWidth  = 22 // " " + bar + " " + "12.2T free"
	driveHereWidth = 7  // "  right"
)

// driveLow is the share of a volume free under which its bar and its free
// space are drawn as a warning.
const driveLow = 0.1

// driveItem draws r, a volume or a place, in one row: its path, the file
// system, a bar of what is used and how much is free, and which panes
// are there.
func (m *Model) driveItem(p *drivesPopup, r driveRow) func(w int, sel bool) []line {
	return func(w int, sel bool) []line {
		on := func(st lipgloss.Style) lipgloss.Style { return st }
		if sel {
			bg := m.st.popSel.GetBackground()
			on = func(st lipgloss.Style) lipgloss.Style { return st.Background(bg) }
		}
		nameSt := m.st.popText
		if sel {
			nameSt = m.st.popSel
		}
		path, v := r.place, r.vol
		if v != nil {
			path = v.MountPoint
		} else {
			v = volumeAt(p.vols, path)
		}
		nameW := max(w-3-driveFSWidth-driveCapWidth-driveHereWidth-1, 1)
		var l line
		l.add(on(m.st.pop), "   ")
		l.add(nameSt, fit(m.shownPath(path), nameW))
		fs, fsSt := "", m.st.popNote
		if v != nil {
			fs = v.FSType
			if v.Network {
				fsSt = m.st.network
			}
		}
		l.add(on(fsSt), " "+fit(fs, driveFSWidth-1))
		if r.vol != nil && r.vol.Size > 0 {
			used := float64(r.vol.Size-min(r.vol.Free, r.vol.Size)) / float64(r.vol.Size)
			bar, free := m.st.jobBar, m.st.jobStat
			if float64(r.vol.Free)/float64(r.vol.Size) < driveLow {
				bar, free = m.st.refusal, m.st.refusal
			}
			l.add(on(m.st.pop), " ")
			m.addBar(&l, used, driveBarWidth, on(bar), on(m.st.track))
			l.add(on(free), " "+rjust(sizeText(float64(r.vol.Free)), 5)+" free")
		} else if r.vol != nil {
			l.add(on(m.st.popNote), rjust("-", driveCapWidth-5)+strings.Repeat(" ", 5))
		} else {
			l.add(on(m.st.pop), strings.Repeat(" ", driveCapWidth))
		}
		l.add(on(m.st.popNote), rjust(m.panesAt(p, r), driveHereWidth))
		l.pad(on(m.st.pop), w)
		return []line{l}
	}
}

// panesAt says which panes are at r: on the volume, or in the place.
func (m *Model) panesAt(p *drivesPopup, r driveRow) string {
	var at [2]bool
	for i, pn := range m.panes {
		path := pn.tab().path
		if r.vol != nil {
			at[i] = volumeAt(p.vols, path) == r.vol
		} else {
			at[i] = path == r.place
		}
	}
	switch {
	case at[0] && at[1]:
		return "both"
	case at[0]:
		return "left"
	case at[1]:
		return "right"
	}
	return ""
}

// goToDrive closes the list of volumes and shows dir in the active pane:
// in its tab, or in a new one. A directory that cannot be read leaves the
// tab where it was.
func (m *Model) goToDrive(dir string, newTab bool) {
	m.closePopup()
	m.log.Debug("enter", logging.KeyDir, dir)
	if newTab {
		m.newTabIn(m.active, dir, "")
		return
	}
	t := m.panes[m.active].tab()
	t.open(m.eng, dir, "", t.path)
}

// addPlace adds dir to the places, and puts the cursor on it.
func (m *Model) addPlace(p *drivesPopup, dir string) tea.Cmd {
	m.places = append(m.places, dir)
	for i, r := range m.driveRows(p) {
		if r.place == dir {
			p.sel = i
		}
	}
	m.log.Info("place added", logging.KeyDir, dir)
	m.line.Say(m.now(), "added "+m.shownPath(dir)+" to places")
	return m.savePlaces()
}

// removePlace takes dir out of the places.
func (m *Model) removePlace(dir string) tea.Cmd {
	m.places = slices.DeleteFunc(m.places, func(p string) bool { return p == dir })
	m.log.Info("place removed", logging.KeyDir, dir)
	m.line.Say(m.now(), "removed "+m.shownPath(dir)+" from places")
	return m.savePlaces()
}

// placesSaver keeps the places in the order they changed: saves run as
// commands, which may start in any order, and one older than the last
// kept is dropped. seq is taken on the screen's goroutine without a lock,
// so that a save stuck on a slow disk never holds the screen; mu orders
// the saves alone.
type placesSaver struct {
	seq    atomic.Uint64
	mu     sync.Mutex
	stored uint64
}

// savePlaces keeps the places as they are now for the next run.
func (m *Model) savePlaces() tea.Cmd {
	save := m.set.SavePlaces
	if save == nil {
		return nil
	}
	s, ps := m.saver, slices.Clone(m.places)
	seq := s.seq.Add(1)
	return func() tea.Msg {
		s.mu.Lock()
		defer s.mu.Unlock()
		if seq <= s.stored {
			return nil
		}
		s.stored = seq
		return placesMsg{err: save(ps)}
	}
}

// placesSaved tells of places that could not be kept.
func (m *Model) placesSaved(msg placesMsg) {
	if msg.err != nil {
		m.log.Warn("the places were not kept", logging.KeyErr, msg.err.Error())
		m.fail("places: not kept: " + msg.err.Error())
	}
}
