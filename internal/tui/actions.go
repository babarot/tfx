package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/babarot/tfx/internal/command"
	"github.com/babarot/tfx/internal/engine"
	"github.com/babarot/tfx/internal/logging"
	"github.com/babarot/tfx/internal/model"
	"github.com/babarot/tfx/internal/name"
	"github.com/babarot/tfx/internal/preview"
	"github.com/babarot/tfx/internal/tui/keymap"
)

// Action is a command of the config file's [[actions]].
type Action struct {
	// Key runs it from a pane; none when empty.
	Key string
	// Name is what the palette and the status line call it.
	Name string
	// Run is the program and its arguments, with the placeholders
	// command.Expand replaces.
	Run []string
	// Interactive gives it the terminal until it ends.
	Interactive bool
	// Confirm asks before it runs.
	Confirm bool
}

// ranMsg says a command tfx started has ended.
type ranMsg struct {
	name string
	// out is the last line it wrote.
	out string
	// terminal says it had the terminal, so it was not counted as running.
	terminal bool
	err      error
}

// takesFiles reports whether argv has a placeholder of the files acted on.
func takesFiles(argv []string) bool {
	return slices.ContainsFunc(argv, func(a string) bool {
		return a == command.PathsPlaceholder || strings.Contains(a, "{path}") || strings.Contains(a, "{name}")
	})
}

// takesName reports whether argv has the placeholder of the name of the
// file acted on.
func takesName(argv []string) bool {
	return slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "{name}") })
}

// runDir is the directory a command run on paths of p runs in, and what
// {dir} becomes: the directory the paths are all in, which in a tree may
// be one open under the tab's, so that a name given to the command is of
// the file acted on; the tab's when they are in several, or there are
// none. one says they are all in one directory.
func runDir(p *tab, paths []string) (dir string, one bool) {
	if len(paths) == 0 {
		return p.path, true
	}
	dir = filepath.Dir(paths[0])
	for _, q := range paths[1:] {
		if filepath.Dir(q) != dir {
			return p.path, false
		}
	}
	return dir, true
}

// takesOther reports whether argv has the placeholder of the other pane's
// directory.
func takesOther(argv []string) bool {
	return slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "{other}") })
}

// runAction runs a on the targets of the active pane, once the user says
// yes when it asks first.
func (m *Model) runAction(a Action) tea.Cmd {
	p := m.panes[m.active].tab()
	if inArchive(p.path) {
		m.line.Refuse(m.now(), a.Name+": "+notOnDisk)
		return nil
	}
	other := m.panes[1-m.active].tab()
	if takesFiles(a.Run) && m.stillReading(p) || takesOther(a.Run) && m.stillReading(other) {
		return nil
	}
	var paths, shown []string
	if takesFiles(a.Run) {
		if paths, shown = m.targets(p); len(paths) == 0 {
			if r, ok := p.current(); !ok || !r.gone {
				m.line.Refuse(m.now(), a.Name+": there is no file to run it on")
			}
			return nil
		}
	}
	dir, one := runDir(p, paths)
	if !one && takesName(a.Run) {
		m.line.Refuse(m.now(), a.Name+": {name} takes files of one directory, and the files marked are in several")
		return nil
	}
	args, err := command.Expand(a.Run, command.Vars{Paths: paths, Dir: dir, Other: other.path})
	if err != nil {
		m.line.Refuse(m.now(), a.Name+": "+err.Error())
		return nil
	}
	run := func() tea.Cmd {
		if len(paths) > 0 {
			clear(p.marks)
		}
		return m.execute(a.Name, dir, args, a.Interactive)
	}
	if !a.Confirm {
		return run()
	}
	body := []string{"Run " + a.Name + "?", ""}
	if len(shown) > 0 {
		body[0] = "Run " + a.Name + " on " + items(shown) + "?"
	}
	body = append(body, "  "+quoted(args))
	m.openPopup(&confirmPopup{title: a.Name, body: body, yes: "run", run: run, hold: holdDirs(p, paths, dir)})
	return nil
}

// bulkRename runs the bulk rename command on the marked files of p, which
// has the terminal until it ends. The command does the renaming, so what
// tfx guarantees of its own renames does not reach it (ADR-025). It is not
// run while a job runs: the jobs cannot be shown while the terminal is
// lent, and the command and a copy or a move could act on the same files.
func (m *Model) bulkRename(p *tab) tea.Cmd {
	if len(m.set.BulkRename) == 0 {
		m.line.Refuse(m.now(), "rename takes one file; set [rename] bulk_command for many")
		return nil
	}
	if n := m.running(); n > 0 {
		m.line.Refuse(m.now(), "rename: wait for the jobs to end, "+plural(n, "job")+" running")
		return nil
	}
	paths, _ := m.targets(p)
	if len(paths) == 0 {
		return nil
	}
	dir, _ := runDir(p, paths)
	args, err := command.Expand(m.set.BulkRename, command.Vars{Paths: paths, Dir: dir, Other: m.panes[1-m.active].tab().path})
	if err != nil {
		m.line.Refuse(m.now(), "rename: "+err.Error())
		return nil
	}
	clear(p.marks)
	return m.execute("rename", dir, args, true)
}

// quoted is args as one line, an argument with a space or a quote in it
// quoted, to show what will run.
func quoted(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		if a == "" || strings.ContainsAny(a, " \t\"'\\") {
			out[i] = strconv.Quote(a)
		}
	}
	return strings.Join(out, " ")
}

// execute runs args in dir: one that takes the terminal has it until it
// ends, and tfx waits; another runs while tfx goes on, and is stopped when tfx
// quits.
func (m *Model) execute(name, dir string, args []string, terminal bool) tea.Cmd {
	m.log.Info("run", "name", name, logging.KeyDir, dir, "args", args)
	if terminal {
		done := func(err error) tea.Msg { return ranMsg{name: name, terminal: true, err: err} }
		m.lent = true
		return tea.Sequence(m.hideImages(), tea.Exec(command.NewTerminal(dir, args), done))
	}
	if m.cmdCtx == nil {
		m.cmdCtx, m.cmdStop = context.WithCancel(context.Background())
	}
	ctx := m.cmdCtx
	m.commands++
	m.line.Say(m.now(), "running "+name)
	return func() tea.Msg {
		out, err := command.RunIn(ctx, dir, args)
		return ranMsg{name: name, out: out, err: err}
	}
}

// ran takes the end of a command: it says how it went, and reads both
// panes again, since it may have changed them.
func (m *Model) ran(msg ranMsg) {
	if msg.terminal {
		m.lent = false
		if m.view != nil {
			m.view.refresh = true
		}
	} else {
		m.commands--
	}
	if msg.err != nil {
		m.log.Error("run failed", "name", msg.name, logging.KeyErr, msg.err.Error(), logging.Stderr(msg.err))
		m.fail(msg.name + ": " + msg.err.Error())
	} else if !msg.terminal {
		said := "done"
		if msg.out != "" {
			said = name.Display(msg.out)
		}
		m.line.Say(m.now(), msg.name+": "+said)
	}
	for _, pn := range m.panes {
		p := pn.tab()
		if p.loaded {
			for _, d := range p.listings() {
				m.eng.Reload(d.view)
			}
		}
	}
}

// hideImages takes the images tfx drew off the terminal before a program
// is given it; they are sent again after.
func (m *Model) hideImages() tea.Cmd {
	var ids []int
	for _, slot := range []*imageSlot{&m.preview.slot, m.viewSlot()} {
		if slot != nil && slot.sent {
			ids = append(ids, slot.id)
			slot.sent = false
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return m.gfx(preview.DeleteImages(ids))
}

// fileTargets are the targets of p, refused when one is a directory.
func (m *Model) fileTargets(p *tab, what string) (paths, shown []string, ok bool) {
	paths, shown = m.targets(p)
	if len(paths) == 0 {
		return nil, nil, false
	}
	rows := p.marked()
	if len(rows) == 0 {
		r, _ := p.current()
		rows = []row{r}
	}
	for _, r := range rows {
		if r.Kind == model.KindDir {
			m.line.Refuse(m.now(), fmt.Sprintf("%s: %s is a directory", what, r.disp))
			return nil, nil, false
		}
	}
	return paths, shown, true
}

// edit opens the targets of p in the editor, which has the terminal until
// it ends.
func (m *Model) edit(p *tab) tea.Cmd {
	if len(m.set.Editor) == 0 {
		// The files would be run as the program.
		m.line.Refuse(m.now(), "edit: no editor is set")
		return nil
	}
	paths, _, ok := m.fileTargets(p, "edit")
	if !ok {
		return nil
	}
	// From a pane there is no line looked at: the file opens at its top.
	dir, one := runDir(p, paths)
	if !one && takesName(m.set.Editor) {
		m.line.Refuse(m.now(), "edit: {name} takes files of one directory, and the files marked are in several")
		return nil
	}
	args, err := command.Expand(m.set.Editor, m.programVars(dir, paths))
	if err != nil {
		m.line.Refuse(m.now(), "edit: "+err.Error())
		return nil
	}
	clear(p.marks)
	return m.execute("edit", dir, args, true)
}

// programVars are what the placeholders of the editor and the opener
// become for paths in dir, from a pane: line 1.
func (m *Model) programVars(dir string, paths []string) command.Vars {
	return command.Vars{Paths: paths, Dir: dir, Other: m.panes[1-m.active].tab().path, Line: 1}
}

// openApp opens each target of p with the system's default app.
func (m *Model) openApp(p *tab) tea.Cmd {
	if len(m.set.Open) == 0 {
		m.line.Refuse(m.now(), "open with the default app: this system has no way to")
		return nil
	}
	paths, shown := m.targets(p)
	if len(paths) == 0 {
		return nil
	}
	// Each file is opened by a run of its own, as the default app of the
	// system takes them.
	args := make([][]string, len(paths))
	for i, path := range paths {
		a, err := command.Expand(m.set.Open, m.programVars(filepath.Dir(path), []string{path}))
		if err != nil {
			m.line.Refuse(m.now(), "open with the default app: "+err.Error())
			return nil
		}
		args[i] = a
	}
	run := func() tea.Cmd {
		clear(p.marks)
		cmds := make([]tea.Cmd, len(paths))
		for i := range paths {
			cmds[i] = m.execute("open "+shown[i], filepath.Dir(paths[i]), args[i], false)
		}
		return tea.Batch(cmds...)
	}
	if len(paths) <= openAtOnce {
		return run()
	}
	m.openPopup(&confirmPopup{title: "open " + items(shown), yes: "open", run: run, hold: holdDirs(p, paths),
		body: []string{fmt.Sprintf("Open %s with the default app, each in its own?", items(shown))}})
	return nil
}

// openAtOnce is how many files O opens without asking: each may start an
// app or a window.
const openAtOnce = 5

// copyPath puts the paths of the targets of p on the clipboard, a line
// each, through the terminal.
func (m *Model) copyPath(p *tab) tea.Cmd {
	paths, shown := m.targets(p)
	if len(paths) == 0 {
		return nil
	}
	m.line.Say(m.now(), "copied the path of "+items(shown))
	return tea.SetClipboard(strings.Join(paths, "\n"))
}

// plural is n things, with the a of one.
func plural(n int, thing string) string {
	if n == 1 {
		return "a " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// readOnly says why nothing is written inside an archive.
const readOnly = "an archive is read only"

// archiveRefusals are the actions refused in a pane inside an archive,
// with why: they write to it, or hand its files, which are not on the
// disk, to another program.
var archiveRefusals = map[keymap.Action]string{
	"rename": readOnly, "mkdir": readOnly, "trash": readOnly, "delete": readOnly,
	"move": readOnly + "; c copies out of it",
	"edit": notOnDisk, "open_app": notOnDisk, "quick_look": notOnDisk, "copy_path": notOnDisk,
	"extract": "c copies out of an archive",
	"finder":  "fd does not look inside an archive",
}

const notOnDisk = "the files of an archive are not on the disk; c copies them out"

// inArchive reports whether path is inside a zip.
func inArchive(path string) bool {
	_, _, ok := model.SplitArchive(path)
	return ok
}

// extract extracts the zip under the cursor of p into a new directory
// beside it, in the directory of its row, named as the zip without .zip.
func (m *Model) extract(p *tab) {
	r, ok := p.current()
	switch {
	case !p.loaded || p.err != nil || !ok || m.stillReading(p):
		return
	case r.gone:
		m.line.Refuse(m.now(), r.disp+" is gone")
		return
	case r.Kind != model.KindFile || !model.IsZip(r.Name):
		m.line.Refuse(m.now(), "extract: "+r.disp+" is not a zip")
		return
	}
	// ".zip", "..zip" and "...zip" leave no name of their own.
	as := r.Name[:len(r.Name)-len(".zip")]
	if strings.Trim(as, ".") == "" {
		as = r.Name + "-extracted"
	}
	m.start(p, engine.JobSpec{Kind: engine.JobExtract, Sources: []string{r.path() + model.ArchiveMark}, Dest: r.dir, As: as})
	m.line.Say(m.now(), "extracting "+r.disp+" to "+name.Display(as))
}
