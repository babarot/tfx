package policy

import (
	"errors"
	"testing"

	"github.com/babarot/tfx/internal/model"
)

func TestRename(t *testing.T) {
	file := func(dev, ino uint64) model.Identity {
		return model.Identity{Exists: true, Kind: model.KindFile, Dev: dev, Ino: ino}
	}
	none := model.Identity{}
	for _, tt := range []struct {
		name     string
		from, to string
		src, dst model.Identity
		err      error
	}{
		{"to a free name", "a", "b", file(1, 10), none, nil},
		{"to itself in another case", "a", "A", file(1, 10), file(1, 10), nil},
		{"to itself in NFC", "\u304b\u3099", "\u304c", file(1, 10), file(1, 10), nil},
		{"onto another file", "a", "b", file(1, 10), file(1, 11), ErrExists},
		{"onto a hard link of it", "a", "h", file(1, 10), file(1, 10), ErrExists},
		{"onto another file in another case", "a", "A", file(1, 10), file(1, 11), ErrExists},
		{"onto the same inode on another device", "a", "A", file(1, 10), file(2, 10), ErrExists},
	} {
		if err := Rename(tt.from, tt.to, tt.src, tt.dst); !errors.Is(err, tt.err) {
			t.Errorf("%s: Rename = %v, want %v", tt.name, err, tt.err)
		}
	}
	if err := Rename("a", "b", none, none); err == nil {
		t.Error("a source that is gone was renamed")
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"a.txt", "日本語", ".hidden", "a b", "...", "^[[31m"} {
		if err := CheckName(ok); err != nil {
			t.Errorf("CheckName(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "a\x00b", "/"} {
		if CheckName(bad) == nil {
			t.Errorf("CheckName(%q) = nil", bad)
		}
	}
}

func TestTransfer(t *testing.T) {
	file := model.Identity{Exists: true, Kind: model.KindFile, Dev: 1, Ino: 1}
	other := model.Identity{Exists: true, Kind: model.KindFile, Dev: 1, Ino: 2}
	dir := model.Identity{Exists: true, Kind: model.KindDir, Dev: 1, Ino: 3}
	dir2 := model.Identity{Exists: true, Kind: model.KindDir, Dev: 1, Ino: 4}
	fifo := model.Identity{Exists: true, Kind: model.KindOther, Dev: 1, Ino: 5}
	none := model.Identity{}
	for _, tt := range []struct {
		name     string
		src, dst model.Identity
		into     bool
		step     Step
		err      error
	}{
		{"a file to a free name", file, none, false, Write, nil},
		{"a file onto a file", file, other, false, Ask, nil},
		{"a file onto itself", file, file, false, 0, ErrSameFile},
		{"a directory onto a directory", dir, dir2, false, Merge, nil},
		{"a directory onto itself", dir, dir, false, 0, ErrSameFile},
		{"a directory into itself", dir, none, true, 0, ErrIntoItself},
		{"a directory onto a file", dir, file, false, 0, ErrKind},
		{"a file onto a directory", file, dir, false, 0, ErrKind},
		{"a pipe", fifo, none, false, 0, ErrSpecial},
		{"a file gone", none, none, false, 0, ErrGone},
	} {
		step, err := Transfer(tt.src, tt.dst, tt.into)
		if step != tt.step || !errors.Is(err, tt.err) {
			t.Errorf("%s: Transfer = %v, %v; want %v, %v", tt.name, step, err, tt.step, tt.err)
		}
	}
}

func TestInside(t *testing.T) {
	for _, tt := range []struct {
		src, dst string
		want     bool
	}{
		{"/a/b", "/a/b", true}, {"/a/b", "/a/b/c", true}, {"/a/b", "/a/bc", false}, {"/a/b", "/a", false}, {"/", "/x", true},
	} {
		if got := Inside(tt.src, tt.dst); got != tt.want {
			t.Errorf("Inside(%q, %q) = %v", tt.src, tt.dst, got)
		}
	}
}

// Copying or moving a directory and something in it, or two files of the
// same name from different directories, is refused before it starts.
func TestSources(t *testing.T) {
	for _, c := range []struct {
		paths []string
		ok    bool
	}{
		{[]string{"/a/x", "/a/y"}, true},
		{[]string{"/a/x", "/a/b/y"}, true},
		{[]string{"/a/b", "/a/bc"}, true},
		{[]string{"/a/b", "/a/b/c"}, false},
		{[]string{"/a/b/c/d", "/a/b"}, false},
		{[]string{"/a/x", "/a/b/x"}, false},
		// The same but for case, or for Unicode form (NFD and NFC).
		{[]string{"/a/a.txt", "/a/b/A.txt"}, false},
		{[]string{"/a/\u304b\u3099.txt", "/a/b/\u304c.txt"}, false},
		{[]string{"/a/a.txt", "/a/b.txt"}, true},
		{[]string{"/a/x"}, true},
		{nil, true},
	} {
		if err := Sources(c.paths); (err == nil) != c.ok {
			t.Errorf("Sources(%q) = %v", c.paths, err)
		}
	}
}
