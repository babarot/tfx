// Package policy decides what a file operation may do from facts alone:
// what is at the source and at the destination, as the file system said.
// It touches no file, so that every decision can be tested without one.
package policy

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/babarot/tfx/internal/model"
)

// ErrExists is why a rename onto another file is refused: that file would
// be lost.
var ErrExists = errors.New("already exists")

// CheckName says why name cannot be a file's name, or nil when it can.
func CheckName(name string) error {
	switch {
	case name == "":
		return errors.New("a name is needed")
	case name == "." || name == "..":
		return fmt.Errorf("%q is not a name a file can have", name)
	case strings.ContainsAny(name, "/\x00"):
		return errors.New("a name cannot hold / or NUL")
	case path.Clean(name) != name:
		return fmt.Errorf("%q is not a name a file can have", name)
	}
	return nil
}

// ErrSpelling is why a rename that changes only the case or the Unicode
// form of a name is refused, on a volume whose exclusive rename takes the
// new spelling for the file itself: renaming without that check could
// replace a file.
var ErrSpelling = errors.New("this volume cannot change only the case or form of a name")

// Respelled reports whether to is from written another way: the same
// name but for its case and its Unicode form, which a volume that ignores
// them takes for one name.
func Respelled(from, to string) bool {
	return from != to && strings.EqualFold(norm.NFC.String(from), norm.NFC.String(to))
}

// Rename decides whether the file src, named from, may be renamed to the
// name to, where dst stands. It is refused onto another file, a hard link
// to src under another name among them. The rename itself is exclusive in
// every case, so that a file put at the destination after this was looked
// at is never replaced either.
func Rename(from, to string, src, dst model.Identity) error {
	switch {
	case !src.Exists:
		return errors.New("the file is gone")
	case !dst.Exists:
		return nil
	case src.Same(dst) && Respelled(from, to):
		return nil
	}
	return ErrExists
}

// Step is what a copy or a move does with one item, decided from what is
// at its source and its destination.
type Step int

const (
	// Write puts the item at a free destination.
	Write Step = iota
	// Merge goes into a directory that is at the destination, deciding
	// for each item in it: a tree is never replaced as a whole, which
	// would delete what is in the destination unseen.
	Merge
	// Ask is a file where a file would go: the user decides whether it is
	// replaced, kept beside, or skipped.
	Ask
)

// Why a copy or a move of an item is refused.
var (
	ErrGone       = errors.New("the file is gone")
	ErrSameFile   = errors.New("is the file itself")
	ErrIntoItself = errors.New("cannot go into itself")
	ErrKind       = errors.New("is in the way: a directory and a file cannot replace each other")
	ErrSpecial    = errors.New("is a device, a socket, a pipe or a link in an archive: not copied")
)

// Transfer decides the step of a copy or a move of src to where dst
// stands. into says that the destination is inside src, by their real
// paths, as when a directory is copied into itself, whose copy would
// never end.
func Transfer(src, dst model.Identity, into bool) (Step, error) {
	switch {
	case !src.Exists:
		return 0, ErrGone
	case src.Kind == model.KindOther:
		return 0, ErrSpecial
	case into:
		return 0, ErrIntoItself
	case !dst.Exists:
		return Write, nil
	case src.Same(dst):
		return 0, ErrSameFile
	case src.Kind == model.KindDir && dst.Kind == model.KindDir:
		return Merge, nil
	case src.Kind == model.KindDir || dst.Kind == model.KindDir:
		return 0, ErrKind
	}
	return Ask, nil
}

// Inside reports whether the real path dst is src or inside it.
func Inside(src, dst string) bool {
	return dst == src || strings.HasPrefix(dst, strings.TrimSuffix(src, "/")+"/")
}

// Sources says why the paths cannot be copied or moved together into one
// directory, or nil when they can: a directory and something under it are
// both among them, which would be handled twice, or two of them in
// different directories have names a volume may take for one, the same
// but for case or Unicode form, which would go to the same place in the
// destination, where a move told to overwrite would lose the first.
func Sources(paths []string) error {
	byName := map[string]string{}
	for _, p := range paths {
		for _, q := range paths {
			if p != q && Inside(p, q) {
				return fmt.Errorf("%s/ and something in it are both marked", path.Base(p))
			}
		}
		n := path.Base(p)
		key := cases.Fold().String(norm.NFC.String(n))
		if o, ok := byName[key]; ok && o != p {
			if on := path.Base(o); on != n {
				return fmt.Errorf("two marked files are named %s and %s: a volume may take them for one name, and they would go to the same place", on, n)
			}
			return fmt.Errorf("two marked files are named %s: they would go to the same place", n)
		}
		byName[key] = p
	}
	return nil
}
