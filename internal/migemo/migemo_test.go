package migemo

import (
	"os"
	"strings"
	"testing"
	"time"
)

const dict = `;; a comment
かんじ	漢字	感じ
かんじゃ	患者
きって	切手
しゃしん	写真
とうきょう	東京
おんな	女
しんぶん	新聞
まっちゃ	抹茶
さんそ	O
test	テスト
`

func TestFind(t *testing.T) {
	d, err := Load(strings.NewReader(dict))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query, text string
		want        [][2]int
	}{
		{"ab", "xAbyabz", [][2]int{{1, 3}, {4, 6}}},
		{"ab", "aab", [][2]int{{1, 3}}},
		{"zz", "none", nil},
		// Offsets are bytes of the text, which has wide characters.
		{"kanji", "a漢字b感じ", [][2]int{{1, 7}, {8, 14}}},
		{"", "abc", nil},
	} {
		got := Compile(d, tt.query).Find(tt.text)
		if len(got) != len(tt.want) {
			t.Errorf("Find(%q, %q) = %v, want %v", tt.query, tt.text, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("Find(%q, %q) = %v, want %v", tt.query, tt.text, got, tt.want)
			}
		}
	}
	var none *Matcher
	if none.Find("a") != nil {
		t.Error("a nil matcher finds")
	}
}

func TestToHiragana(t *testing.T) {
	for _, tt := range []struct{ in, kana, rest string }{
		{"kanji", "かんじ", ""},
		{"kitte", "きって", ""},
		// A last n may start な or be ん: it is left for the completions.
		{"shashin", "しゃし", "n"},
		{"toukyou", "とうきょう", ""},
		{"kan", "か", "n"},
		{"ky", "", "ky"},
		{"ka-do", "かーど", ""},
		{"2024nenn", "2024ねん", ""},
	} {
		kana, rest := toHiragana(tt.in)
		if kana != tt.kana || rest != tt.rest {
			t.Errorf("toHiragana(%q) = %q, %q, want %q, %q", tt.in, kana, rest, tt.kana, tt.rest)
		}
	}
}

func TestMatch(t *testing.T) {
	d, err := Load(strings.NewReader(dict))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query, name string
		want        bool
	}{
		{"kanji", "漢字テスト.txt", true},
		{"kanji", "かんじ.md", true},
		{"kanji", "カンジ.md", true},
		{"kan", "患者リスト", true}, // かんじゃ starts with かん
		{"kan", "写真", false},
		{"sha", "写真.jpg", true},
		{"kitte", "切手.png", true},
		{"READ", "readme.md", true},
		{"tokyo", "東京", false}, // とうきょう, not ときょ
		{"toukyou", "東京", true},
		{"写真", "写真.jpg", true},
		{"onna", "女の子", true},
		{"onnna", "女の子", true},
		{"shimbun", "新聞", true},
		{"matcha", "抹茶", true},
		{"test", "テスト結果", true},
		{"sanso", "foo.go", false},
		{"", "anything", false},
	} {
		if got := Compile(d, tt.query).Match(tt.name); got != tt.want {
			t.Errorf("%q in %q: %v, want %v", tt.query, tt.name, got, tt.want)
		}
	}
	// Without a dictionary, kana still match.
	if !Compile(nil, "kanji").Match("カンジ") || Compile(nil, "kanji").Match("漢字") {
		t.Error("without a dictionary")
	}
}

// The dictionary of C/Migemo loads, and one letter, which starts the
// most readings, compiles in time.
func TestRealDict(t *testing.T) {
	path := os.Getenv("TFX_MIGEMO_DICT")
	if path == "" {
		t.Skip("TFX_MIGEMO_DICT is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	start := time.Now()
	d, err := Load(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d readings in %v", d.Len(), time.Since(start))
	start = time.Now()
	Compile(d, "k")
	if took := time.Since(start); took > 100*time.Millisecond {
		t.Errorf("k compiled in %v", took)
	}
	// Every word read with a kana that k starts is matched.
	for range 3 {
		if m := Compile(d, "k"); !m.Match("漢字") || !m.Match("会社") || !m.Match("切手") {
			t.Error("k misses a word")
		}
	}
	if !Compile(d, "kanji").Match("漢字") {
		t.Error("漢字 is not found")
	}
}

// Readings a Japanese user types, against the real dictionary.
func TestRealDictReadings(t *testing.T) {
	path := os.Getenv("TFX_MIGEMO_DICT")
	if path == "" {
		t.Skip("TFX_MIGEMO_DICT is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := Load(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query, name string
		want        bool
	}{
		{"onna", "女の子.txt", true},
		{"annai", "案内状.pdf", true},
		{"konnichiha", "こんにちは.md", true},
		{"onnna", "女の子.txt", true},
		{"shimbun", "新聞.pdf", true},
		{"matcha", "抹茶.jpg", true},
		{"test", "テスト結果.csv", true},
		{"sa", "Documents", false}, // 酸素 is O in the dictionary
		{"n", "report-2024.pdf", false},
		{"ta", "music", false},
	} {
		if got := Compile(d, tt.query).Match(tt.name); got != tt.want {
			t.Errorf("%q in %q: %v, want %v", tt.query, tt.name, got, tt.want)
		}
	}
}
