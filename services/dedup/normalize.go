package dedup

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// title is a video title prepared for comparison.
type title struct {
	// text is the normalised title without bracketed additions, numbers and noise words.
	text  string
	grams map[string]struct{}
	// marks are typed numbers ("e" episode, "s" season, "op"/"ed" anime opening/ending, "v" volume) → sorted values.
	marks map[string][]int
	// nums are the other numbers (years included), sorted, unique.
	nums []int
}

var (
	rexBracket = regexp.MustCompile(`[(\[{【〔][^)\]}】〕]*[)\]}】〕]`)
	// hashtags without digits right after "#" ("#shorts", not "#21")
	rexHashtag = regexp.MustCompile(`#[^\s\d#][^\s#]*`)
)

// markWords map a word before a number to its mark class.
var markWords = map[string]string{
	"episode": "e", "episodes": "e", "episodio": "e", "ep": "e", "eps": "e", "e": "e", "folge": "e", "teil": "e", "part": "e",
	"pt": "e", "kapitel": "e", "chapter": "e", "ch": "e", "第": "e",
	"season": "s", "staffel": "s", "s": "s",
	"op": "op", "opening": "op", "ncop": "op",
	"ed": "ed", "ending": "ed", "nced": "ed",
	"vol": "v", "volume": "v",
}

// canonWords unify spellings in the text part.
var canonWords = map[string]string{
	"opening": "op", "ncop": "op", "ending": "ed", "nced": "ed",
	"episode": "ep", "episodes": "ep", "episodio": "ep", "folge": "ep", "e": "ep", "eps": "ep",
	"teil": "part", "pt": "part", "kapitel": "chapter", "ch": "chapter",
	"staffel": "season", "s": "season", "volume": "vol",
	"and": "&", "und": "&",
}

// noiseWords say nothing about the content of a video.
var noiseWords = map[string]bool{
	"official": true, "offizielles": true, "offizielle": true, "video": true, "musikvideo": true, "music": true, "audio": true,
	"lyrics": true, "lyric": true, "hd": true, "hq": true, "uhd": true, "fhd": true, "remastered": true, "remaster": true,
	"mv": true, "m": true, "v": true, "creditless": true, "clean": true, "textless": true, "nc": true, "sub": true, "subs": true,
	"subbed": true, "dub": true, "dubbed": true, "eng": true, "english": true, "ger": true, "german": true, "deutsch": true,
	"engsub": true, "p": true, "k": true, "fps": true, "full": true, "version": true, "reupload": true, "re": true,
	"upload": true, "uploaded": true, "the": true, "a": true, "der": true, "die": true, "das": true, "&": true,
}

var resolutions = map[int]bool{144: true, 240: true, 360: true, 480: true, 720: true, 1080: true, 1440: true, 2160: true, 4320: true}

var fold = transform.Chain(norm.NFKD, runes.Remove(runes.In(unicode.Mn)), norm.NFKC)

// foldText lower-cases s, removes accents and turns full-width forms into ASCII.
func foldText(s string) string {
	out, _, err := transform.String(fold, s)
	if err != nil {
		out = s
	}
	return strings.ToLower(out)
}

// tokens splits s into words and numbers: "op1" → "op", "1"; "s01e12" → "s", "01", "e", "12".
func tokens(s string) []string {
	var res []string
	var cur []rune
	kind := 0 // 1 letter, 2 digit
	flush := func() {
		if len(cur) > 0 {
			res = append(res, string(cur))
			cur = cur[:0]
		}
	}
	for _, r := range s {
		k := 0
		switch {
		case unicode.IsDigit(r):
			k = 2
		case unicode.IsLetter(r):
			k = 1
		case r == '&':
			flush()
			res = append(res, "&")
			kind = 0
			continue
		}
		if k == 0 || k != kind {
			flush()
		}
		kind = k
		if k != 0 {
			cur = append(cur, r)
			// CJK characters are words of their own
			if k == 1 && (unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)) {
				flush()
				kind = 0
			}
		}
	}
	flush()
	return res
}

func isNum(t string) (int, bool) {
	if t == "" || t[0] < '0' || t[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(t)
	return n, err == nil
}

// numbers extracts the typed marks and the other numbers of the token list; resolutions ("1080p", "4k") and frame
// rates are dropped.
func numbers(toks []string) (map[string][]int, []int) {
	marks := map[string][]int{}
	var nums []int
	for i := 0; i < len(toks); i++ {
		n, ok := isNum(toks[i])
		if !ok {
			continue
		}
		next := ""
		if i+1 < len(toks) {
			next = toks[i+1]
		}
		switch {
		case next == "p" && resolutions[n], next == "k" && (n == 4 || n == 8), next == "fps", next == "bit":
			i++
			continue
		}
		if i > 0 {
			if cls, ok := markWords[toks[i-1]]; ok {
				marks[cls] = append(marks[cls], n)
				continue
			}
		}
		nums = append(nums, n)
	}
	for k, v := range marks {
		slices.Sort(v)
		marks[k] = slices.Compact(v)
	}
	slices.Sort(nums)
	return marks, slices.Compact(nums)
}

// words is the text part: canonical words without numbers and noise.
func words(toks []string) []string {
	var res []string
	for _, t := range toks {
		if _, ok := isNum(t); ok {
			continue
		}
		if c, ok := canonWords[t]; ok {
			t = c
		}
		if noiseWords[t] {
			continue
		}
		res = append(res, t)
	}
	return res
}

func newTitle(s string) title {
	f := rexHashtag.ReplaceAllString(foldText(s), " ")
	all := tokens(f)
	marks, nums := numbers(all)
	w := words(tokens(rexBracket.ReplaceAllString(f, " ")))
	if len(w) == 0 {
		w = words(all)
	}
	text := strings.Join(w, " ")
	return title{text: text, grams: trigrams(w), marks: marks, nums: nums}
}

// trigrams of the words, padded like PostgreSQL's pg_trgm ("  w", " wo", "wor", "ord", "rd ").
func trigrams(ws []string) map[string]struct{} {
	res := map[string]struct{}{}
	for _, w := range ws {
		r := []rune("  " + w + " ")
		for i := 0; i+3 <= len(r); i++ {
			res[string(r[i:i+3])] = struct{}{}
		}
	}
	return res
}

// similarity of two titles (0..1): the mean of the Jaccard index and the overlap with the smaller trigram set, so an
// added word ("Full", a channel name) costs less than a different one.
func similarity(a, b title) float64 {
	if len(a.grams) == 0 || len(b.grams) == 0 {
		return 0
	}
	inter := 0
	small, large := a.grams, b.grams
	if len(small) > len(large) {
		small, large = large, small
	}
	for g := range small {
		if _, ok := large[g]; ok {
			inter++
		}
	}
	union := len(a.grams) + len(b.grams) - inter
	jac := float64(inter) / float64(union)
	overlap := float64(inter) / float64(len(small))
	return (jac + overlap) / 2
}

// conflict reports titles that name different parts: an opening and an ending, a mark class both have with
// different values ("OP1" vs "OP2", "Folge 3" vs "Folge 4"), plain numbers on both sides without any in common, or a
// small plain number on one side only.
func conflict(a, b title) bool {
	if themeKind(a) != "" && themeKind(b) != "" && themeKind(a) != themeKind(b) {
		return true
	}
	for cls, av := range a.marks {
		if bv, ok := b.marks[cls]; ok && !slices.Equal(av, bv) {
			return true
		}
	}
	if len(a.nums) > 0 && len(b.nums) > 0 {
		for _, n := range a.nums {
			if slices.Contains(b.nums, n) {
				return false
			}
		}
		return true
	}
	// "Llamas with Hats" vs "Llamas with Hats 2": a sequel number on one side only
	return len(a.nums) == 0 && hasSmall(b.nums) || len(b.nums) == 0 && hasSmall(a.nums)
}

// hasSmall reports a number that is neither a year nor a large count.
func hasSmall(nums []int) bool {
	return slices.ContainsFunc(nums, func(n int) bool { return n < 1000 })
}

// normUploader makes channel names comparable: "Foo - Topic", "FooVEVO", "Foo Official" → "foo".
func normUploader(s string) string {
	s = foldText(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, " - topic")
	s = strings.TrimSuffix(s, "vevo")
	var b strings.Builder
	for _, w := range tokens(s) {
		if w == "official" || w == "offiziell" || w == "channel" {
			continue
		}
		b.WriteString(w)
	}
	return b.String()
}

// themeKind is "op" or "ed" for an anime opening or ending (numbered, or named as a word), else "".
func themeKind(t title) string {
	op := len(t.marks["op"]) > 0 || hasWord(t.text, "op")
	ed := len(t.marks["ed"]) > 0 || hasWord(t.text, "ed")
	switch {
	case op && !ed:
		return "op"
	case ed && !op:
		return "ed"
	}
	return ""
}

func hasWord(text string, w string) bool {
	return slices.Contains(strings.Fields(text), w)
}
