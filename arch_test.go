package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The packages and what each may import, from the bottom layer up. A
// package imports only from lower layers and only the outside modules
// listed for it; the parts of the standard library that reach outside the
// process belong to one package each. docs/architecture.md shows this
// table, and TestArchitectureDoc keeps the two the same. Test files are
// not checked: a test may import what helps it.
//
// A package not in the table fails the test, so a new one is placed here
// on purpose.
var layers = []layer{
	{"internal/model", 0, nil, nil, "The values passed between packages: a directory's entries as read, and the volume they are on"},
	{"internal/logging", 0, nil, nil, "The slog logger, the log file, the attribute keys, and the records kept in memory for the screen"},
	{"internal/version", 0, nil, nil, "The release version, which the release tooling updates"},
	{"internal/near", 0, nil, nil, "The closest of a few names to one mistyped, for a did-you-mean"},
	{"internal/theme", 0, nil, nil, "The color schemes, the only place colors come from"},
	{"internal/migemo", 0, nil, nil, "Finding Japanese names by their reading in romaji, with C/Migemo's dictionary"},
	{"internal/fuzzy", 0, nil, nil, "Narrowing paths by letters typed in their order, ranked as fzf ranks them"},
	{"internal/name", 0, nil, []string{"golang.org/x/text"}, "The name a file is shown by: control characters made visible, then NFC"},
	{"internal/tui/statusline", 0, nil, nil, "What the status line shows, and for how long"},
	{"internal/config", 1, []string{"internal/near", "internal/theme"}, []string{"github.com/pelletier/go-toml/v2"}, "Reading the config file and reporting its mistakes where they are"},
	{"internal/tui/keymap", 1, []string{"internal/near"}, nil, "Keys bound to actions by name"},
	{"internal/policy", 1, []string{"internal/model"}, []string{"golang.org/x/text"}, "What a file operation may do, decided from facts alone: how a rename is done, which names a file can have"},
	{"internal/command", 1, []string{"internal/model"}, nil, "Running other programs without a shell: the commands the config file names, such as the trash command, and fd for the finder"},
	{"internal/preview", 1, []string{"internal/name", "internal/theme"}, []string{"github.com/alecthomas/chroma/v2", "github.com/charmbracelet/x/ansi", "golang.org/x/image"}, "What a preview shows of a file's head: highlighted text, a hex dump, an image in half blocks or encoded for the terminal to draw"},
	{"internal/archive", 2, []string{"internal/model"}, []string{"golang.org/x/text"}, "Reading zip files, whose inside is shown as a read-only directory, with their names made safe"},
	{"internal/store", 2, nil, nil, "What tfx remembers between runs, in files of its own: where the screen was split, and the places"},
	{"internal/fs", 2, []string{"internal/model"}, []string{"github.com/fsnotify/fsnotify", "golang.org/x/sys/unix"}, "Reading and changing the file system: a directory's entries (getattrlistbulk on macOS), the volume a path is on and the volumes mounted, watching a directory for changes, and renaming without replacing"},
	{"internal/engine", 3, []string{"internal/logging", "internal/model", "internal/policy"}, nil, "What tfx knows of the directories on screen, and the one place that reads and changes them: generations, limits on reads at once, watches and polls, renames, and the finder's listing"},
	{"internal/tui", 4, []string{"internal/command", "internal/engine", "internal/fuzzy", "internal/logging", "internal/migemo", "internal/model", "internal/name", "internal/policy", "internal/preview", "internal/theme", "internal/tui/keymap", "internal/tui/statusline"}, []string{"charm.land/bubbletea/v2", "charm.land/lipgloss/v2", "github.com/charmbracelet/ultraviolet", "github.com/charmbracelet/x/ansi"}, "The screen: the two panes, the log area, the status line, the popups, the finder and the mouse"},
	{"internal/app", 5, []string{"internal/archive", "internal/command", "internal/config", "internal/engine", "internal/fs", "internal/logging", "internal/migemo", "internal/model", "internal/store", "internal/tui", "internal/tui/keymap", "internal/version"}, nil, "Putting it together: flags, the config file, the log, the keymap, the engine, and starting the screen"},
	{"", 6, []string{"internal/app"}, nil, "Calls app.Run"},
	{"demo/internal/recording", 4, []string{"internal/fs", "internal/model"}, nil, "What the demo runs on: a made-up home directory with fixed contents and times, shown at /home/demo"},
	{"demo", 6, []string{"demo/internal/recording", "internal/engine", "internal/logging", "internal/tui", "internal/tui/keymap"}, nil, "Runs the real screen and engine on the made-up home directory, for recording the README with VHS"},
}

// layer is a package's place: its layer, the packages of this module
// (named by their path in it) and outside modules it may import, and what
// it does.
type layer struct {
	pkg      string
	layer    int
	local    []string
	external []string
	does     string
}

// reach are the parts of the standard library that reach outside the
// process, and the packages allowed to use each: running other programs
// belongs to the package that runs the trash command, the actions and the
// editor, and the system calls to the package that reads the disk, and to
// that one for stopping a command with what it started, and to the demo
// for removing its files when its terminal is closed.
var reach = map[string][]string{
	"net":      {},
	"net/http": {},
	"os/exec":  {"internal/command"},
	"syscall":  {"demo", "internal/command", "internal/fs"},
}

const module = "github.com/babarot/tfx"

type goPackage struct {
	ImportPath string
	Imports    []string
}

// targets are the systems tfx is built for. Each package's imports are
// read for every one of them and put together, so that a file only one
// system builds is checked on every system the tests run on.
var targets = []string{"darwin", "linux"}

func listPackages(t *testing.T) []goPackage {
	t.Helper()
	byPath := map[string]*goPackage{}
	var order []string
	for _, goos := range targets {
		cmd := exec.Command("go", "list", "-json", "./...")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH=arm64", "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v", goos, err)
		}
		dec := json.NewDecoder(bytes.NewReader(out))
		for {
			var p goPackage
			if err := dec.Decode(&p); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("go list for %s: %v", goos, err)
			}
			have := byPath[p.ImportPath]
			if have == nil {
				byPath[p.ImportPath] = &p
				order = append(order, p.ImportPath)
				continue
			}
			for _, imp := range p.Imports {
				if !slices.Contains(have.Imports, imp) {
					have.Imports = append(have.Imports, imp)
				}
			}
		}
	}
	pkgs := make([]goPackage, len(order))
	for i, path := range order {
		pkgs[i] = *byPath[path]
	}
	return pkgs
}

func TestArchitecture(t *testing.T) {
	for _, p := range listPackages(t) {
		rel := strings.TrimPrefix(strings.TrimPrefix(p.ImportPath, module), "/")
		i := slices.IndexFunc(layers, func(l layer) bool { return l.pkg == rel })
		if i < 0 {
			t.Errorf("%s is not in the layer table in arch_test.go and docs/architecture.md", p.ImportPath)
			continue
		}
		l := layers[i]
		for _, imp := range p.Imports {
			switch {
			case strings.HasPrefix(imp, module+"/"):
				dep := strings.TrimPrefix(imp, module+"/")
				if !slices.Contains(l.local, dep) {
					t.Errorf("%s imports %s, which is not in its allowed imports", p.ImportPath, imp)
				}
			case strings.Contains(strings.SplitN(imp, "/", 2)[0], "."):
				if !slices.ContainsFunc(l.external, func(m string) bool { return imp == m || strings.HasPrefix(imp, m+"/") }) {
					t.Errorf("%s imports %s, an outside module not allowed for it", p.ImportPath, imp)
				}
			default:
				if who, ok := reach[imp]; ok && !slices.Contains(who, rel) {
					t.Errorf("%s imports %s, which only %s may use", p.ImportPath, imp, strings.Join(who, ", "))
				}
			}
		}
	}
}

// TestLayersGoDownward checks the table itself: every allowed import is a
// package of a lower layer.
func TestLayersGoDownward(t *testing.T) {
	layerOf := map[string]int{}
	for _, l := range layers {
		layerOf[l.pkg] = l.layer
	}
	for _, l := range layers {
		for _, dep := range l.local {
			dl, ok := layerOf[dep]
			if !ok || dl >= l.layer {
				t.Errorf("%s (layer %d) may import %s (layer %d, known %v)", l.pkg, l.layer, dep, dl, ok)
			}
		}
	}
}

// TestNoUnusedImportAllowed checks that every package of the table exists
// and every import it allows is made, so the table tells what each
// package depends on. An outside
// module is used when the module or a package in it is imported. reach is
// not checked: it limits who may use a package, and a package no one uses
// is still limited.
func TestNoUnusedImportAllowed(t *testing.T) {
	imports := map[string][]string{}
	for _, p := range listPackages(t) {
		rel := strings.TrimPrefix(strings.TrimPrefix(p.ImportPath, module), "/")
		imports[rel] = p.Imports
	}
	for _, l := range layers {
		imps, ok := imports[l.pkg]
		if !ok {
			t.Errorf("%s is in the table but is not a package", pkgName(l.pkg))
			continue
		}
		for _, dep := range l.local {
			if !slices.Contains(imps, module+"/"+dep) {
				t.Errorf("%s may import %s but does not; remove it from the table", pkgName(l.pkg), dep)
			}
		}
		for _, m := range l.external {
			if !slices.ContainsFunc(imps, func(imp string) bool { return imp == m || strings.HasPrefix(imp, m+"/") }) {
				t.Errorf("%s may import %s but does not; remove it from the table", pkgName(l.pkg), m)
			}
		}
	}
}

// pkgName is a package of the table as people call it.
func pkgName(pkg string) string {
	if pkg == "" {
		return "main"
	}
	return pkg
}

var update = flag.Bool("update", false, "rewrite the layer table in docs/architecture.md")

const (
	docPath  = "docs/architecture.md"
	docStart = "<!-- layers:start -->"
	docEnd   = "<!-- layers:end -->"
)

// docTable is the layer table as docs/architecture.md shows it.
func docTable() string {
	var b strings.Builder
	b.WriteString("| Layer | Package | Does | May import | Outside modules |\n|---|---|---|---|---|\n")
	for _, l := range layers {
		name := "`" + l.pkg + "`"
		if l.pkg == "" {
			name = "`main`"
		}
		join := func(ss []string) string {
			if len(ss) == 0 {
				return "-"
			}
			q := make([]string, len(ss))
			for i, s := range ss {
				q[i] = "`" + s + "`"
			}
			return strings.Join(q, ", ")
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", l.layer, name, l.does, join(l.local), join(l.external))
	}
	b.WriteString("\nStandard library packages that reach outside the process:\n\n| Package | Only in |\n|---|---|\n")
	names := make([]string, 0, len(reach))
	for n := range reach {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		who := make([]string, len(reach[n]))
		for i, w := range reach[n] {
			who[i] = "`" + w + "`"
		}
		if len(who) == 0 {
			who = []string{"none"}
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", n, strings.Join(who, ", "))
	}
	return b.String()
}

func TestArchitectureDoc(t *testing.T) {
	src, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(src)
	start, end := strings.Index(doc, docStart), strings.Index(doc, docEnd)
	if start < 0 || end < start {
		t.Fatalf("%s has no %s ... %s block", docPath, docStart, docEnd)
	}
	want := docStart + "\n" + docTable() + docEnd
	got := doc[start : end+len(docEnd)]
	if got == want {
		return
	}
	if *update {
		if err := os.WriteFile(docPath, []byte(doc[:start]+want+doc[end+len(docEnd):]), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("the layer table in %s differs from arch_test.go; run go test -run TestArchitectureDoc -update", docPath)
}
