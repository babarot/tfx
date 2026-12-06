// Package fuzzy narrows a list of paths by a few typed characters, as fzf
// does: a path matches when it holds the characters in their order, in
// any case, and the paths are ranked by how well they match. Characters
// matched one after another, right after a separator (/ _ - . or a space)
// or at an uppercase letter that starts a word, and in the file name
// rather than in the directories above it, rank higher.
package fuzzy

import (
	"strings"
	"unicode"
)

// The points a match is given. Each character matched is worth
// scoreMatch, more where it starts a word or follows the character
// matched before it, and in the file name; a gap between two characters
// matched costs a little, more for its first character than for the rest.
// They are constants: they rank, and what ranks well is not a matter of
// taste.
const (
	scoreMatch       = 16
	bonusSlash       = 10
	bonusBoundary    = 8
	bonusCamel       = 7
	bonusConsecutive = 6
	bonusName        = 4
	penaltyGapStart  = 3
	penaltyGapExtend = 1
)

// none marks a place where no match ends.
const none = -1 << 30

// Pattern is what is typed, ready to match paths against.
type Pattern struct {
	q []rune
}

// Compile is the pattern of query. An empty query matches every path,
// with no character matched.
func Compile(query string) Pattern {
	return Pattern{q: []rune(strings.ToLower(query))}
}

// Empty reports whether the pattern has no character.
func (p Pattern) Empty() bool { return len(p.q) == 0 }

// Score is how well path matches, higher being better, and whether it
// matches at all.
func (p Pattern) Score(path string) (int, bool) {
	s, _, ok := p.match(path, false)
	return s, ok
}

// Positions are the characters of path the best match takes, as indexes of
// its runes, in order; nil when path does not match.
func (p Pattern) Positions(path string) []int {
	_, pos, _ := p.match(path, true)
	return pos
}

// ScoreAt is the score of path matched at pos, rune indexes in order, as
// Score counts it: for a match found another way, such as a reading of
// Japanese words, to rank among the others.
func ScoreAt(path string, pos []int) int {
	rs := []rune(path)
	bonus := bonuses(rs)
	total := 0
	for k, i := range pos {
		if i < 0 || i >= len(rs) {
			continue
		}
		total += scoreMatch + bonus[i]
		if k > 0 {
			switch gap := i - pos[k-1] - 1; {
			case gap == 0:
				total += bonusConsecutive
			case gap > 0:
				total -= penaltyGapStart + penaltyGapExtend*(gap-1)
			}
		}
	}
	return total
}

// bonuses are what each rune of rs adds to a match on it: for where it
// stands in a word, and for being in the file name.
func bonuses(rs []rune) []int {
	b := make([]int, len(rs))
	name := 0
	for i, r := range rs {
		if r == '/' && i < len(rs)-1 {
			name = i + 1
		}
	}
	for i, r := range rs {
		switch {
		case i == 0:
			b[i] = bonusBoundary
		case rs[i-1] == '/':
			b[i] = bonusSlash
		case strings.ContainsRune("_-. ", rs[i-1]):
			b[i] = bonusBoundary
		case unicode.IsUpper(r) && !unicode.IsUpper(rs[i-1]):
			b[i] = bonusCamel
		}
		if i >= name {
			b[i] += bonusName
		}
	}
	return b
}

// match finds the best match of p in path: the best score among every way
// of taking the characters in order, and, with pos, the runes it takes.
func (p Pattern) match(path string, pos bool) (int, []int, bool) {
	if len(p.q) == 0 {
		return 0, nil, true
	}
	rs := []rune(path)
	lower := make([]rune, len(rs))
	for i, r := range rs {
		lower[i] = unicode.ToLower(r)
	}
	// Most paths fail here, at the cost of one pass.
	j := 0
	for _, r := range lower {
		if j < len(p.q) && r == p.q[j] {
			j++
		}
	}
	if j < len(p.q) {
		return 0, nil, false
	}
	n, m := len(rs), len(p.q)
	bonus := bonuses(rs)
	// cur[i] is the best score of the characters so far with the last at
	// rune i; from[j][i] where the one before it was, to walk back.
	prev, cur := make([]int, n), make([]int, n)
	var from [][]int
	if pos {
		from = make([][]int, m)
	}
	for j := range m {
		if pos {
			from[j] = make([]int, n)
		}
		// gap is the best score of the character before ending two or
		// more runes back, the gap to here paid, and gapAt where it ended.
		gap, gapAt := none, -1
		for i := range n {
			cur[i] = none
			if j > 0 && i >= 2 {
				gap -= penaltyGapExtend
				if c := prev[i-2] - penaltyGapStart; c > gap {
					gap, gapAt = c, i-2
				}
			}
			if lower[i] != p.q[j] {
				continue
			}
			s := scoreMatch + bonus[i]
			if j == 0 {
				cur[i] = s
				continue
			}
			best, at := gap, gapAt
			if i >= 1 && prev[i-1] != none && prev[i-1]+bonusConsecutive >= best {
				best, at = prev[i-1]+bonusConsecutive, i-1
			}
			if best <= none/2 {
				continue
			}
			cur[i] = best + s
			if pos {
				from[j][i] = at
			}
		}
		prev, cur = cur, prev
	}
	best, end := none, -1
	for i, s := range prev {
		if s > best {
			best, end = s, i
		}
	}
	if end < 0 {
		return 0, nil, false
	}
	if !pos {
		return best, nil, true
	}
	out := make([]int, m)
	for j, i := m-1, end; j >= 0; j-- {
		out[j] = i
		i = from[j][i]
	}
	return best, out, true
}
