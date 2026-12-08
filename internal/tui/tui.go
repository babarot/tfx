// Package tui is tfx's screen. It reads keys by action through the keymap,
// draws in the theme's colors alone, and asks the engine for every
// directory it shows: it never reads the disk itself, so a slow volume
// cannot stop it. What it does goes to the log, never to the terminal it
// draws on.
package tui

import (
	"context"
	"image"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/migemo"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/theme"
	"github.com/babarot/tfx/internal/tui/keymap"
	"github.com/babarot/tfx/internal/tui/statusline"
)

// Engine is what the screen asks for directories. internal/app gives the
// real one; tests give one that answers at once.
type Engine interface {
	// Open shows the directory at path in v, and returns the generation
	// of the results to come.
	Open(v engine.View, path string) uint64
	// Reload reads v's directory again.
	Reload(v engine.View)
	// Forget stops reading for v: no result of it comes after.
	Forget(v engine.View)
	// Events is where the results come.
	Events() <-chan engine.Event
	// Rename renames the entry from in dir to to, never onto another
	// file. It may take long on a slow volume: the screen calls it from a
	// command, never while drawing or handling a key.
	Rename(dir, from, to string) error
	// Start starts a job, whose states come as events; Stop stops it,
	// Answer answers its question, and Retry starts it again for what
	// failed, returning the new job's ID (0 when there is none).
	Start(spec engine.JobSpec) uint64
	Stop(id uint64)
	Answer(id uint64, a engine.Answer)
	Retry(id uint64) uint64
	// Peek reads at most n bytes from the start of a file, for the
	// preview and the viewer; from a command, as Rename.
	Peek(ctx context.Context, path string, n int) ([]byte, error)
	// List reads the entries of the directory at path, as the inside of
	// a zip for its preview.
	List(ctx context.Context, path string) ([]model.Entry, error)
	// Mounts are the volumes mounted, for the list of volumes; from a
	// command, as Rename.
	Mounts() ([]model.Volume, error)
	// Find starts listing everything under dir for the finder, the hidden
	// files among them when hidden is set, and returns the generation of
	// its events; StopFind stops the find of gen. A find started stops the
	// one before.
	Find(dir string, hidden bool) uint64
	StopFind(gen uint64)
}

// Settings are what the screen takes from the config file and the
// environment.
type Settings struct {
	// ThemeDark and ThemeLight are the themes for a dark and a light
	// terminal background.
	ThemeDark, ThemeLight string
	// Dir is the directory the panes start in, as an absolute path.
	Dir string
	// Home is the home directory, which the screen writes as ~; none
	// when it is empty.
	Home string
	// Trash is the trash command of the config file, to say on the
	// status line whether there is one.
	Trash []string
	// BulkRename is the command that renames the marked files, with the
	// placeholders command.Expand replaces, {paths} among them; none when
	// empty ([rename] bulk_command).
	BulkRename []string
	// Run is the run's ID: the files this run writes for a moment are
	// named with it, and not shown.
	Run string
	// PreviewSplit puts the preview below both panes ([preview] position
	// "split"), instead of in place of the other pane.
	PreviewSplit bool
	// TabNumbers puts each tab's number before its name ([tabs]
	// show_numbers). NewTabDir is the directory a new tab opens: one of
	// NewTabCurrent, NewTabHome, NewTabStart.
	TabNumbers bool
	NewTabDir  string
	// Layout is where the screen was split when tfx last ran.
	Layout Layout
	// SaveLayout keeps the layout for the next run; nil keeps nothing.
	SaveLayout func(Layout) error
	// Places are the directories the list of volumes shows besides them,
	// as absolute paths, kept from the last run. SavePlaces keeps them
	// for the next as they change; nil keeps nothing.
	Places     []string
	SavePlaces func([]string) error
	// Actions are the commands of the config file's [[actions]].
	Actions []Action
	// Sort is the order a new tab lists its rows in, and ShowHidden
	// whether it shows the hidden files ([pane]).
	Sort       Sort
	ShowHidden bool
	// Tree says a new tab shows its directory as a tree ([pane] view).
	Tree bool
	// LogRows is how many records the log area shows; 0 starts with it
	// hidden, and LogRowsShare gives it its share of the screen ([log]
	// rows).
	LogRows int
	// LineNumbers starts the viewer with its line numbers shown ([viewer]
	// line_numbers).
	LineNumbers bool
	// Editor is the editor and its arguments, with the placeholders
	// command.Expand replaces: {paths} among them.
	Editor []string
	// Open is the program that opens a file with its app and its
	// arguments, as Editor, run for each file; none when there is no
	// such program.
	Open []string
	// QuickLook shows paths in Quick Look and returns when its window is
	// closed or ctx is stopped; nil where there is no Quick Look.
	QuickLook func(ctx context.Context, paths []string) error
	// Finder says fd was found, which the finder runs: without it, the
	// finder is refused.
	Finder bool
	// Migemo loads the migemo dictionary; nil when there is none.
	Migemo func() (*migemo.Dict, error)
	// NoPlaceholders says the terminal answers the kitty graphics query
	// but does not draw its placeholders, as WezTerm: images are drawn
	// with half blocks there.
	NoPlaceholders bool
	// Records are the log's records the log area shows; none when nil.
	Records *logging.Records
	// Location is the time zone times are shown in; time.Local when nil.
	Location *time.Location
	// Now is the clock of the status line; time.Now when nil.
	Now func() time.Time
}

// The views of the engine the two panes are.
const (
	leftView  engine.View = 0
	rightView engine.View = 1
)

// Model is the screen's state.
type Model struct {
	eng Engine
	km  keymap.Map
	log *slog.Logger
	set Settings
	loc *time.Location
	now func() time.Time
	// commands is how many commands tfx started run while it goes on;
	// cmdStop stops them, as tfx quits.
	commands int
	// lent says a program has the terminal: images are not sent.
	lent    bool
	cmdCtx  context.Context
	cmdStop context.CancelFunc
	// ql is the Quick Look window open, nil when none is; qlGen numbers
	// them.
	ql    *quickLookState
	qlGen uint64
	// qlDone is closed when the last window started has ended.
	qlDone chan struct{}

	panes  [2]*pane
	active int
	// views is the last view of the engine given out: the panes' first,
	// then each directory opened in a tree.
	views engine.View
	line  statusline.Line
	// due is when the status line is next drawn again by time alone; zero
	// when no tick is coming.
	due time.Time

	// places are the places of the list of volumes; saver keeps them.
	places []string
	saver  *placesSaver

	// pop is the popup open, nil when none is; popTop is the row it is
	// drawn from, -1 until it is placed; box is it as last drawn.
	pop    popup
	popTop int
	box    popupBox
	// comp is the screen as last drawn, as layers the mouse asks what is
	// under the pointer; drag follows the pointer while a scrollbar's
	// thumb is held; last is the last click on a row, for a double click.
	comp *lipgloss.Compositor
	drag func(x, y int)
	// left and split are the shares of the layout (Layout); resized says
	// a drag changed them, to be saved when it ends.
	left, split float64
	resized     bool
	last        lastClick

	// jobs are the jobs started, by ID, as their last event said, and
	// jobOrder their IDs in the order they started. retried are those
	// tried again; hidden the question of a job put aside, by its file.
	jobs     map[uint64]engine.Job
	jobOrder []uint64
	retried  map[uint64]bool
	hidden   map[uint64]string
	// paces are the paces of the jobs not ended, by ID (see pace.go);
	// stopping the jobs asked to stop that have not ended yet.
	paces    map[uint64]*jobPace
	stopping map[uint64]bool
	// jobRows are the jobs of the rows of the job list as last drawn, 0
	// for a row of none.
	jobRows []uint64
	// leftSaid are the directories where files left by tfx were told of.
	leftSaid map[string]bool

	// search is the search being typed; lastQuery the last one done, for
	// search_next. dict is the migemo dictionary once loaded, and match
	// the matcher of matchQuery with matchDict.
	search     *searchState
	lastQuery  string
	dict       *migemo.Dict
	match      *migemo.Matcher
	matchQuery string
	matchDict  *migemo.Dict

	// preview is the preview, view the viewer when it is open.
	preview previewState
	view    *viewState
	// wrap and numbers are how the viewer shows a file, kept from one file
	// to the next: lines folded at the width, and the line numbers.
	wrap, numbers bool
	// kitty is true once the terminal says it draws images, cell the
	// pixels of a cell as it says; gfx sends to it what draws or takes
	// away an image (tea.Raw; a test records it instead).
	kitty bool
	cell  image.Point
	// lowColor says the colors reach the terminal with fewer than 24
	// bits: the image ID a placeholder carries in its color would change.
	lowColor bool
	gfx      func(seq string) tea.Cmd

	// logShown says the log area is shown, room given (see logHeight).
	// logOpen says it is open over the panes (see logview.go), from line
	// logTop; logFollow keeps it at the latest records as they come.
	logShown  bool
	logOpen   bool
	logTop    int
	logFollow bool
	// failRecs is how many records the log had added when the status line
	// last said a failure (see fail).
	failRecs uint64

	width, height int
	// light is true once the terminal says its background is light.
	light bool
	st    styles
}

// New makes the screen.
func New(eng Engine, km keymap.Map, log *slog.Logger, set Settings) *Model {
	if set.Sort.By == "" {
		set.Sort.By = SortName
	}
	m := &Model{eng: eng, km: km, log: log, set: set, loc: set.Location, now: set.Now, logShown: set.LogRows != 0}
	if m.loc == nil {
		m.loc = time.Local
	}
	if m.now == nil {
		m.now = time.Now
	}
	m.panes = [2]*pane{newPane(leftView), newPane(rightView)}
	m.views = rightView
	m.left, m.split = set.Layout.Left, set.Layout.Split
	m.places, m.saver = slices.Clone(set.Places), &placesSaver{}
	m.popTop = -1
	m.numbers = set.LineNumbers
	m.st = newStyles(m.palette())
	m.gfx = func(seq string) tea.Cmd { return tea.Raw(seq) }
	m.jobs, m.retried, m.hidden, m.leftSaid = map[uint64]engine.Job{}, map[uint64]bool{}, map[uint64]string{}, map[string]bool{}
	m.paces, m.stopping = map[uint64]*jobPace{}, map[uint64]bool{}
	for _, pn := range m.panes {
		m.setUp(pn.tab())
	}
	return m
}

// Run shows the screen until it quits.
func Run(ctx context.Context, eng Engine, km keymap.Map, log *slog.Logger, set Settings) error {
	m := New(eng, km, log, set)
	// Whatever ends the screen, a signal included, the Quick Look window
	// goes with it: it is in a process group of its own.
	defer m.closeQuickLook(qlStopWait)
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}

// eventMsg is a result of the engine.
type eventMsg engine.Event

// logMsg says the log has a new record.
type logMsg struct{}

// tickMsg comes when the status line may change by time alone.
type tickMsg time.Time

// Init opens the start directory in both panes, and listens to the engine
// and the log.
func (m *Model) Init() tea.Cmd {
	for _, pn := range m.panes {
		p := pn.tab()
		p.open(m.eng, m.set.Dir, "", "")
	}
	cmds := []tea.Cmd{m.listen(), m.watchLog(), tea.Raw(terminalQuery), m.loadMigemo()}
	if m.set.ThemeDark != m.set.ThemeLight {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

// listen waits for the engine's next result.
func (m *Model) listen() tea.Cmd {
	ch := m.eng.Events()
	return func() tea.Msg { return eventMsg(<-ch) }
}

// watchLog waits for the log's next record.
func (m *Model) watchLog() tea.Cmd {
	if m.set.Records == nil {
		return nil
	}
	ch := m.set.Records.Changed()
	return func() tea.Msg {
		<-ch
		return logMsg{}
	}
}

// Update handles a message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	m.dropStalePopup()
	m.askNext()
	return m, tea.Batch(cmd, m.syncPreview())
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	// Input queued between lending the terminal and the program taking it
	// is dropped: a key could start a job that acts on the files the
	// program is about to change (ADR-025). ctrl+c still quits.
	if m.lent {
		switch msg := msg.(type) {
		case tea.KeyPressMsg:
			if msg.String() != keymap.Interrupt {
				return nil
			}
		case tea.PasteMsg, tea.MouseMsg:
			return nil
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.popTop = -1
	case tea.BackgroundColorMsg:
		m.light = !msg.IsDark()
		m.st = newStyles(m.palette())
	case eventMsg:
		cmd := m.event(engine.Event(msg))
		return tea.Batch(cmd, m.listen(), m.tick())
	case logMsg:
		return m.watchLog()
	case tickMsg:
		m.due = time.Time{}
		m.measureAll()
		return m.tick()
	case tea.KeyPressMsg:
		cmd := m.key(msg)
		return tea.Batch(cmd, m.tick())
	case tea.PasteMsg:
		if m.pop == nil && m.search != nil {
			m.searchPaste(msg.Content)
		}
		if m.pop != nil {
			if sp := m.pop.spec(m); sp.text != nil {
				before := sp.text.String()
				sp.text.insert(msg.Content)
				return sp.textEdited(before)
			}
		}
	case tea.MouseMsg:
		return tea.Batch(m.mouse(msg), m.tick())
	case renamedMsg:
		m.renamed(msg)
		return m.tick()
	case peekedMsg:
		m.previewed(msg)
	case encodedMsg:
		m.encoded(msg)
	case migemoMsg:
		m.migemoLoaded(msg)
	case narrowedMsg:
		return m.narrowed(msg)
	case ranMsg:
		m.ran(msg)
		return m.tick()
	case quickLookEnded:
		m.quickLookEnded(msg)
		return m.tick()
	case mountsMsg:
		m.mountsRead(msg)
	case placesMsg:
		m.placesSaved(msg)
	default:
		m.terminalAnswer(msg)
	}
	return nil
}

// event takes a result of the engine to the pane it is for. A directory
// that could not be entered is told of, and left for the one the pane came
// from. What the finder found goes to the finder.
func (m *Model) event(ev engine.Event) tea.Cmd {
	if ev.Job != nil {
		m.jobEvent(*ev.Job)
		return nil
	}
	if ev.Find != nil {
		return m.findEvent(*ev.Find)
	}
	defer m.seekAll()
	for _, pn := range m.panes {
		p := pn.tab()
		for _, d := range p.opened {
			if d.view != ev.View {
				continue
			}
			ok, failed := p.applyOpen(d, ev, m.now())
			if ok && failed == nil {
				m.sayLeft(d)
			}
			if failed != nil {
				m.fail(name.Display(filepath.Base(d.path)) + ": " + readError(failed) + "; folded")
			}
			return nil
		}
		if p.view != ev.View {
			continue
		}
		ok, failed := p.apply(ev, m.now())
		if ok && failed == nil {
			m.sayLeft(&p.listing)
		}
		if !ok || failed == nil {
			return nil
		}
		m.fail(name.Display(filepath.Base(p.path)) + ": " + readError(failed))
		p.open(m.eng, p.from, filepath.Base(p.path), "")
		return nil
	}
	return nil
}

// seekAll puts the cursor of each tab shown on the entry the finder chose
// for it, once its row shows.
func (m *Model) seekAll() {
	for _, pn := range m.panes {
		m.seekFound(pn.tab())
	}
}

// tick asks to be woken when the screen may change by time alone: the
// status line, a row that stops standing out, the pace of a job, or the
// stop key waiting for its second press.
func (m *Model) tick() tea.Cmd {
	now := m.now()
	due := m.line.Due(now)
	for _, pn := range m.panes {
		p := pn.tab()
		if until := p.freshUntil(now); !until.IsZero() && (due.IsZero() || until.Before(due)) {
			due = until
		}
	}
	for _, until := range []time.Time{m.paceDue(now), m.armedDue(now), m.finderDue(now)} {
		if !until.IsZero() && (due.IsZero() || until.Before(due)) {
			due = until
		}
	}
	if due.IsZero() || (!m.due.IsZero() && !due.Before(m.due)) {
		return nil
	}
	m.due = due
	return tea.Tick(due.Sub(m.now()), func(t time.Time) tea.Msg { return tickMsg(t) })
}

// View draws the screen. The terminal's cursor shows only in a text box,
// where it is typed.
func (m *Model) View() tea.View {
	s, cur := m.frame()
	v := tea.NewView(s)
	v.Cursor = cur
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// palette is the theme for the terminal's background.
func (m *Model) palette() theme.Palette {
	n := m.set.ThemeDark
	if m.light {
		n = m.set.ThemeLight
	}
	p, ok := theme.Get(n)
	if !ok {
		p, _ = theme.Get(theme.DefaultDark)
	}
	return p
}
