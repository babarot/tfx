// Package migemo finds Japanese names by their reading typed in romaji,
// as C/Migemo does: "kanji" finds 漢字, かんじ and カンジ. It reads
// C/Migemo's dictionary (migemo-dict, UTF-8), whose lines are a reading
// in hiragana and the words read so, split by tabs.
package migemo

import (
	"bufio"
	"io"

	"sort"
	"strings"
	"unicode"
)

// Dict is a migemo dictionary: readings in order, with their words.
type Dict struct {
	yomi  []string
	words [][]string
}

// Load reads a dictionary in C/Migemo's format. Lines that start with ;
// are comments.
func Load(r io.Reader) (*Dict, error) {
	d := &Dict{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	type entry struct {
		yomi  string
		words []string
	}
	var es []entry
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == ';' {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		es = append(es, entry{parts[0], parts[1:]})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].yomi < es[j].yomi })
	d.yomi = make([]string, len(es))
	d.words = make([][]string, len(es))
	for i, e := range es {
		d.yomi[i], d.words[i] = e.yomi, e.words
	}
	return d, nil
}

// Matcher says whether a name has what a query finds in it.
type Matcher struct {
	root *node
}

type node struct {
	next map[rune]*node
	end  bool
}

// Compile is the matcher of query: the query itself, in any case, and,
// when it is romaji, the hiragana and katakana it spells and the words
// of d read so, or read starting so. d may be nil.
func Compile(d *Dict, query string) *Matcher {
	m := &Matcher{root: &node{}}
	q := strings.ToLower(query)
	if q == "" {
		return m
	}
	m.add(q)
	if !isASCII(q) {
		return m
	}
	for _, sp := range spellings(q) {
		kana, rest := toHiragana(sp)
		for _, c := range completions(rest) {
			if h := kana + c; h != q {
				m.add(h)
				m.add(toKatakana(h))
				m.addWords(d, h)
			}
		}
	}
	// Words the dictionary reads in letters: "test" is テスト.
	m.addWords(d, q)
	return m
}

// addWords adds the words of d whose reading starts with prefix. A word
// in ASCII is left out: the query itself finds ASCII, and the dictionary
// has words such as O (酸素, さんそ) and 3 (さん) that are in most names.
func (m *Matcher) addWords(d *Dict, prefix string) {
	if d == nil {
		return
	}
	for i := sort.SearchStrings(d.yomi, prefix); i < len(d.yomi) && strings.HasPrefix(d.yomi[i], prefix); i++ {
		for _, w := range d.words[i] {
			if !isASCII(w) {
				m.add(strings.ToLower(w))
			}
		}
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func (m *Matcher) add(s string) {
	if s == "" {
		return
	}
	n := m.root
	for _, r := range s {
		if n.next == nil {
			n.next = map[rune]*node{}
		}
		c, ok := n.next[r]
		if !ok {
			c = &node{}
			n.next[r] = c
		}
		n = c
	}
	n.end = true
}

// Match says whether name holds a string the matcher finds, in any case.
func (m *Matcher) Match(name string) bool {
	if m == nil || m.root.next == nil {
		return false
	}
	rs := []rune(strings.ToLower(name))
	for i := range rs {
		n := m.root
		for _, r := range rs[i:] {
			if n = n.next[r]; n == nil {
				break
			}
			if n.end {
				return true
			}
		}
	}
	return false
}

// Find gives where name holds what the matcher finds, as byte offsets
// [start, end) in name, in order and not overlapping: at each place the
// longest match is taken, and the search goes on after it.
func (m *Matcher) Find(name string) [][2]int {
	if m == nil || m.root.next == nil {
		return nil
	}
	type at struct {
		r rune
		b int
	}
	var rs []at
	for b, r := range name {
		rs = append(rs, at{unicode.ToLower(r), b})
	}
	var out [][2]int
	for i := 0; i < len(rs); {
		n, end := m.root, -1
		for j := i; j < len(rs); j++ {
			if n = n.next[rs[j].r]; n == nil {
				break
			}
			if n.end {
				end = j + 1
			}
		}
		if end < 0 {
			i++
			continue
		}
		to := len(name)
		if end < len(rs) {
			to = rs[end].b
		}
		out = append(out, [2]int{rs[i].b, to})
		i = end
	}
	return out
}

// Len is the number of readings, for the log.
func (d *Dict) Len() int { return len(d.yomi) }
