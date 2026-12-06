// Package keymap binds keys to actions by name. The screen never writes a
// key in its code: it asks for an action ("copy", "trash") and draws the
// key hints and the ? list from here, so every key can be changed under
// [keys] in the config file.
//
// Keys are written as Bubble Tea reports key presses: "a", "A", "enter",
// "ctrl+p", "shift+tab".
package keymap

import (
	"fmt"
	"slices"
	"strings"

	"github.com/babarot/tfx/internal/near"
)

// Action is something a key does, named as it is under [keys], for what it
// does rather than for the key.
type Action string

// Scope is where an action's keys are read. An action in ScopeGlobal or
// ScopeNav is read in every other scope too, so its keys may not be used by
// any other action, but one that claims it (see claims); an action in
// another scope only shares its scope.
type Scope string

const (
	ScopeGlobal Scope = "global"
	ScopeNav    Scope = "nav"
	// ScopePane is read while a pane has the keys, with no popup open.
	ScopePane Scope = "pane"
	// ScopeViewer is read while the viewer shows a file, besides nav and
	// global.
	ScopeViewer Scope = "viewer"
	// ScopePopup is read by a popup that lists things to choose from.
	ScopePopup Scope = "popup"
	// ScopeConfirm is read by a popup that asks a yes or no question.
	ScopeConfirm Scope = "confirm"
	// ScopeConflict is read by the popup a job opens when a file is
	// already where it would put one.
	ScopeConflict Scope = "conflict"
	// ScopeInput is read while a text box has the focus.
	ScopeInput Scope = "input"
	// ScopeJobs is read by the list of jobs.
	ScopeJobs Scope = "jobs"
	// ScopeDrives is read by the list of volumes and places.
	ScopeDrives Scope = "drives"
)

// borrowed are the actions of other scopes a scope also reads, so that
// their keys are checked against its own: the popup that asks about a
// file in the way stops its job as the list of jobs does, and the list of
// volumes opens a new tab as a pane does.
var borrowed = map[Scope][]Action{ScopeConflict: {"stop_job"}, ScopeDrives: {"new_tab"}}

// claims are the actions that may share the keys of a nav action, by the
// action they share: where both are read, the claiming one is tried first
// and passes the key on when it has nothing to do with it. None does yet.
var claims = map[Action]Action{}

// Def is an action with its default keys and the words the key hints show.
type Def struct {
	Action Action
	Scope  Scope
	Keys   []string
	Help   string
}

// Defaults are every action with its keys, in the order the ? list shows
// them.
var Defaults = []Def{
	{"quit", ScopeGlobal, []string{"q"}, "quit"},
	{"help", ScopeGlobal, []string{"?"}, "keys"},
	{"palette", ScopeGlobal, []string{"ctrl+p"}, "commands"},
	{"preview", ScopeGlobal, []string{"v"}, "preview"},
	{"drives", ScopeGlobal, []string{"L"}, "drives"},
	{"jobs", ScopeGlobal, []string{"J"}, "jobs"},
	// Shows or hides the log area under the panes.
	{"toggle_log", ScopeGlobal, []string{"ctrl+l"}, "log"},

	{"up", ScopeNav, []string{"up", "k"}, "up"},
	{"down", ScopeNav, []string{"down", "j"}, "down"},
	{"top", ScopeNav, []string{"home", "g"}, "top"},
	{"bottom", ScopeNav, []string{"end", "G"}, "bottom"},
	{"page_up", ScopeNav, []string{"pgup", "ctrl+u"}, "page up"},
	{"page_down", ScopeNav, []string{"pgdown", "ctrl+d"}, "page down"},

	// Enters a directory or an archive, or shows a file in the viewer. In
	// a tree it makes the directory the tab's.
	{"open", ScopePane, []string{"enter"}, "open"},
	// Open in a list. In a tree, unfold opens a directory in place, or
	// goes into it when it is open, and shows a file in the viewer; fold
	// folds an open directory, or goes to the directory a row is in.
	{"unfold", ScopePane, []string{"l", "right"}, "unfold"},
	{"parent", ScopePane, []string{"backspace"}, "parent"},
	{"fold", ScopePane, []string{"h", "left"}, "fold"},
	{"switch_pane", ScopePane, []string{"tab"}, "pane"},
	{"mark", ScopePane, []string{"space"}, "mark"},
	{"copy", ScopePane, []string{"c"}, "copy"},
	{"move", ScopePane, []string{"m"}, "move"},
	// Runs the trash command of the config file; with none set it does
	// nothing but say so, since deleting instead could not be undone.
	{"trash", ScopePane, []string{"d"}, "trash"},
	{"delete", ScopePane, []string{"D"}, "delete"},
	{"rename", ScopePane, []string{"r"}, "rename"},
	{"mkdir", ScopePane, []string{"K"}, "make a directory"},
	{"extract", ScopePane, []string{"U"}, "extract"},
	{"edit", ScopePane, []string{"e"}, "editor"},
	{"open_app", ScopePane, []string{"O"}, "default app"},
	// Opens the targets in a Quick Look window; macOS only.
	{"quick_look", ScopePane, []string{"p"}, "Quick Look"},
	{"copy_path", ScopePane, []string{"Y"}, "copy path"},
	{"retry", ScopePane, []string{"R"}, "retry"},
	{"search", ScopePane, []string{"/"}, "search"},
	{"search_next", ScopePane, []string{"n"}, "next match"},
	// Lists everything under the tab's directory with fd, narrowed as one
	// types, and goes to what is chosen.
	{"finder", ScopePane, []string{"f"}, "find"},
	// How the tab shown lists its directory: the hidden files shown or
	// not, and the order chosen from a list.
	{"toggle_hidden", ScopePane, []string{"."}, "hidden files"},
	{"sort", ScopePane, []string{"s"}, "sort"},
	// Shows the tab as a list or as a tree.
	{"toggle_tree", ScopePane, []string{"T"}, "tree"},
	// The tabs of the active pane: up to nine, a new one right of the one
	// shown. The last tab of a pane is not closed.
	{"new_tab", ScopePane, []string{"t"}, "new tab"},
	{"close_tab", ScopePane, []string{"x"}, "close tab"},
	{"next_tab", ScopePane, []string{"]"}, "next tab"},
	{"prev_tab", ScopePane, []string{"["}, "previous tab"},
	{"tab_1", ScopePane, []string{"1"}, "tab 1"},
	{"tab_2", ScopePane, []string{"2"}, "tab 2"},
	{"tab_3", ScopePane, []string{"3"}, "tab 3"},
	{"tab_4", ScopePane, []string{"4"}, "tab 4"},
	{"tab_5", ScopePane, []string{"5"}, "tab 5"},
	{"tab_6", ScopePane, []string{"6"}, "tab 6"},
	{"tab_7", ScopePane, []string{"7"}, "tab 7"},
	{"tab_8", ScopePane, []string{"8"}, "tab 8"},
	{"tab_9", ScopePane, []string{"9"}, "tab 9"},

	// The viewer, over the panes: moving is nav's. Search and go to line
	// ask in a popup. The editor opens at the line shown at the top.
	{"find", ScopeViewer, []string{"/"}, "search"},
	{"find_next", ScopeViewer, []string{"n"}, "next match"},
	{"find_prev", ScopeViewer, []string{"N"}, "previous match"},
	{"toggle_wrap", ScopeViewer, []string{"w"}, "wrap"},
	{"scroll_left", ScopeViewer, []string{"left", "h"}, "scroll left"},
	{"scroll_right", ScopeViewer, []string{"right", "l"}, "scroll right"},
	{"toggle_numbers", ScopeViewer, []string{"#"}, "line numbers"},
	{"goto_line", ScopeViewer, []string{":"}, "go to line"},
	{"edit_here", ScopeViewer, []string{"e"}, "editor at this line"},

	{"choose", ScopePopup, []string{"enter"}, "choose"},

	{"confirm", ScopeConfirm, []string{"y"}, "yes"},

	// No mouse click makes overwrite: it cannot be undone.
	{"overwrite", ScopeConflict, []string{"o"}, "overwrite"},
	{"skip", ScopeConflict, []string{"s"}, "skip"},
	{"keep_both", ScopeConflict, []string{"r"}, "keep both"},

	// Stops a job at its next step; what it was writing is removed.
	{"stop_job", ScopeJobs, []string{"x"}, "stop"},

	// The places of the list of volumes: the directory of the active pane
	// added, the place chosen removed.
	{"add_place", ScopeDrives, []string{"a"}, "add a place"},
	{"remove_place", ScopeDrives, []string{"d"}, "remove a place"},

	{"accept", ScopeInput, []string{"enter"}, "accept"},
	{"erase", ScopeInput, []string{"backspace"}, "erase"},
	{"erase_word", ScopeInput, []string{"ctrl+w"}, "erase word"},
}

// renamed are the actions that were renamed, by their old name. A [keys]
// entry under an old name is a mistake that names the new one; the old name
// is not read, so that a file is fixed once rather than read two ways.
var renamed = map[string]Action{}

// removed are the actions that are gone, with nothing in their place, by
// name, with why. A [keys] entry for one is a mistake that says so.
var removed = map[string]string{}

// The fixed keys are read before any action and cannot be bound.
const (
	// Interrupt quits from anywhere.
	Interrupt = "ctrl+c"
	// Back steps back one level everywhere: it empties a text box, then
	// closes the popup.
	Back = "esc"
)

// Fixed are the fixed keys and what each does.
var Fixed = map[string]string{
	Interrupt: "quits from anywhere",
	Back:      "steps back one level everywhere",
}

// Map is the keys of every action, after the config file.
type Map struct {
	defs map[Action]Def
	keys map[Action][]string
}

// Default is the map with every action at its default keys.
func Default() Map {
	m := Map{defs: map[Action]Def{}, keys: map[Action][]string{}}
	for _, d := range Defaults {
		m.defs[d.Action] = d
		m.keys[d.Action] = slices.Clone(d.Keys)
	}
	return m
}

// Keys are action's keys; none for an action that does not exist or was
// turned off.
func (m Map) Keys(a Action) []string { return slices.Clone(m.keys[a]) }

// Help is the words the key hints show for action.
func (m Map) Help(a Action) string { return m.defs[a].Help }

// Matches reports whether a key press, as Bubble Tea writes it, is one of
// action's keys.
func (m Map) Matches(a Action, pressed string) bool {
	return slices.Contains(m.keys[a], pressed)
}

// InPane is the action a key runs in a pane, if one does: an action of a
// pane, of moving, or of everywhere.
func (m Map) InPane(key string) (Action, bool) {
	for _, d := range Defaults {
		if (d.Scope == ScopePane || d.Scope == ScopeNav || d.Scope == ScopeGlobal) && slices.Contains(m.keys[d.Action], key) {
			return d.Action, true
		}
	}
	return "", false
}

// Actions are the actions of scope, in the order of Defaults.
func (m Map) Actions(s Scope) []Action {
	var as []Action
	for _, d := range Defaults {
		if d.Scope == s {
			as = append(as, d.Action)
		}
	}
	return as
}

// Problem is a mistake in what [keys] sets: Action is the setting, Index the
// key in its list (or -1 for the whole value), AtKey whether the action's
// name itself is the mistake.
type Problem struct {
	Action  string
	Index   int
	AtKey   bool
	Message string
}

// Apply returns base with the actions in set given those keys, replacing
// their own; [] turns an action off. A key set for an action is taken away
// from any action that has it by default and would meet it, so A = "x"
// does not leave x also on its default owner. Every mistake is returned
// rather than ignored, since a key that never matches looks like a bug: an
// unknown action, a key no key press is read as, a fixed key, and two
// actions set to the same key where they meet.
func Apply(base Map, set map[string][]string) (Map, []Problem) {
	m := Map{defs: base.defs, keys: map[Action][]string{}}
	for a, ks := range base.keys {
		m.keys[a] = slices.Clone(ks)
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	slices.Sort(names)
	var ps []Problem
	for _, n := range names {
		a := Action(n)
		if to, ok := renamed[n]; ok {
			ps = append(ps, Problem{Action: n, Index: -1, AtKey: true, Message: fmt.Sprintf("keys.%s: %q was renamed to %q", n, n, to)})
			continue
		}
		if why, ok := removed[n]; ok {
			ps = append(ps, Problem{Action: n, Index: -1, AtKey: true, Message: fmt.Sprintf("keys.%s: %q is no longer an action: %s", n, n, why)})
			continue
		}
		if _, ok := m.defs[a]; !ok {
			ps = append(ps, Problem{Action: n, Index: -1, AtKey: true, Message: fmt.Sprintf("keys.%s: %s", n, unknownAction(n))})
			continue
		}
		bad := false
		for i, k := range set[n] {
			if err := CheckKey(k); err != nil {
				ps = append(ps, Problem{Action: n, Index: i, Message: fmt.Sprintf("keys.%s: %v", n, err)})
				bad = true
			}
		}
		if !bad {
			m.keys[a] = slices.Clone(set[n])
		}
	}
	if len(ps) > 0 {
		return Map{}, ps
	}
	// A key set in the file wins over a default it meets.
	for _, c := range m.conflicts() {
		_, firstSet := set[string(c.first)]
		_, secondSet := set[string(c.second)]
		if firstSet == secondSet {
			continue
		}
		loser := c.second
		if secondSet {
			loser = c.first
		}
		m.keys[loser] = slices.DeleteFunc(m.keys[loser], func(k string) bool { return k == c.key })
	}
	for _, c := range m.conflicts() {
		ps = append(ps, Problem{Action: string(c.second), Index: slices.Index(m.keys[c.second], c.key),
			Message: fmt.Sprintf("keys.%s: %q is also %s's key", c.second, c.key, c.first)})
	}
	if len(ps) > 0 {
		return Map{}, ps
	}
	return m, nil
}

type conflict struct {
	key           string
	first, second Action
}

// meets reports whether keys of actions in scopes a and b can be read at the
// same time.
func meets(a, b Scope) bool {
	wide := func(s Scope) bool { return s == ScopeGlobal || s == ScopeNav }
	return a == b || wide(a) || wide(b)
}

// meet reports whether the keys of a and b can be read at the same time:
// their scopes meet, or the scope of one reads the other. An action and the
// nav action it claims share keys, so their keys are not said to meet.
func meet(a, b Def) bool {
	if claims[a.Action] == b.Action || claims[b.Action] == a.Action {
		return false
	}
	return meets(a.Scope, b.Scope) || slices.Contains(borrowed[a.Scope], b.Action) || slices.Contains(borrowed[b.Scope], a.Action)
}

// conflicts are the keys two actions share where they meet, in the order of
// Defaults.
func (m Map) conflicts() []conflict {
	var cs []conflict
	for i, a := range Defaults {
		for _, b := range Defaults[i+1:] {
			if !meet(a, b) {
				continue
			}
			for _, k := range m.keys[a.Action] {
				if slices.Contains(m.keys[b.Action], k) {
					cs = append(cs, conflict{key: k, first: a.Action, second: b.Action})
				}
			}
		}
	}
	return cs
}

// unknownAction says an action does not exist, naming a close one when
// there is.
func unknownAction(name string) string {
	names := make([]string, len(Defaults))
	for i, d := range Defaults {
		names[i] = string(d.Action)
	}
	if a, ok := near.Closest(name, names); ok {
		return fmt.Sprintf("%q is not an action; did you mean %q?", name, a)
	}
	for _, d := range Defaults {
		if a := string(d.Action); strings.Contains(a, name) || strings.Contains(name, a) {
			return fmt.Sprintf("%q is not an action; did you mean %q?", name, a)
		}
	}
	return fmt.Sprintf("%q is not an action", name)
}
