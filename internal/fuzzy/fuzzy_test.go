package fuzzy

import (
	"slices"
	"sort"
	"testing"
)

// rank is paths that match query, best first, ties by the shorter path.
func rank(query string, paths []string) []string {
	p := Compile(query)
	type hit struct {
		path  string
		score int
	}
	var hits []hit
	for _, s := range paths {
		if sc, ok := p.Score(s); ok {
			hits = append(hits, hit{s, sc})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return len(hits[i].path) < len(hits[j].path)
	})
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.path
	}
	return out
}

// The characters must come in their order, in any case.
func TestOrder(t *testing.T) {
	p := Compile("abc")
	for s, want := range map[string]bool{
		"abc": true, "a-b-c": true, "xAxBxC": true, "acb": false, "ab": false, "": false, "cba": false,
	} {
		if _, ok := p.Score(s); ok != want {
			t.Errorf("%q matches %q: %v", "abc", s, ok)
		}
	}
	if _, ok := Compile("").Score("anything"); !ok {
		t.Error("an empty query does not match")
	}
	if !Compile("").Empty() || Compile("a").Empty() {
		t.Error("Empty is wrong")
	}
}

// Characters one after another rank above the same characters apart.
func TestConsecutive(t *testing.T) {
	got := rank("main", []string{"m_a_i_n.txt", "main.txt"})
	if want := []string{"main.txt", "m_a_i_n.txt"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// A match right after a separator, or at an uppercase letter that starts a
// word, ranks above one inside a word.
func TestSeparators(t *testing.T) {
	for _, tt := range []struct {
		query string
		paths []string
	}{
		{"fb", []string{"xfxb", "foo_bar"}},
		{"fb", []string{"xfxb", "foo-bar"}},
		{"fb", []string{"xfxb", "foo.bar"}},
		{"fb", []string{"xfxb", "fooBar"}},
		{"cf", []string{"ocxf", "cmd/fx"}},
	} {
		if got := rank(tt.query, tt.paths); len(got) != 2 || got[0] != tt.paths[1] {
			t.Errorf("%q in %q: %q", tt.query, tt.paths, got)
		}
	}
}

// A match in the file name ranks above one in the directories above it,
// and the best place is taken, not the first.
func TestNamePart(t *testing.T) {
	got := rank("main", []string{"main/readme.md", "src/cmd/main.go"})
	if got[0] != "src/cmd/main.go" {
		t.Errorf("got %q", got)
	}
	pos := Compile("main").Positions("domain/main.go")
	if want := []int{7, 8, 9, 10}; !slices.Equal(pos, want) {
		t.Errorf("positions %v, want %v", pos, want)
	}
}

func TestNoMatch(t *testing.T) {
	p := Compile("zz")
	if _, ok := p.Score("abc/def"); ok {
		t.Error("matched")
	}
	if pos := p.Positions("abc/def"); pos != nil {
		t.Errorf("positions %v", pos)
	}
}

// Runes are characters, not bytes, and case folds beyond ASCII.
func TestUnicode(t *testing.T) {
	p := Compile("写真")
	pos := p.Positions("docs/旅行の写真.jpg")
	if want := []int{8, 9}; !slices.Equal(pos, want) {
		t.Errorf("positions %v, want %v", pos, want)
	}
	if _, ok := Compile("ÉTÉ").Score("photos/été.png"); !ok {
		t.Error("case does not fold beyond ASCII")
	}
}

// ScoreAt counts a match found another way as Score does.
func TestScoreAt(t *testing.T) {
	p := Compile("main")
	for _, s := range []string{"src/main.go", "m_a_i_n", "domain/main.go"} {
		sc, _ := p.Score(s)
		if at := ScoreAt(s, p.Positions(s)); at != sc {
			t.Errorf("%q: ScoreAt %d, Score %d", s, at, sc)
		}
	}
}
