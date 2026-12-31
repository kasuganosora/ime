package japanese

import (
	"fmt"
	"time"

	"github.com/kasuganosora/ime/core/ja"
)

// CandidateRewriter transforms or augments a candidate list after Viterbi
// decoding and kana-budget construction. Implementations must be safe for
// concurrent calls and respect the max candidate budget.
type CandidateRewriter interface {
	Rewrite(reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate
}

// ContextualCandidateRewriter is an optional extension of CandidateRewriter
// that also receives preceding committed text (prevSurface) to resolve
// cross-clause homophones and continuations.
type ContextualCandidateRewriter interface {
	CandidateRewriter
	RewriteWithContext(prevSurface, reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate
}

// SymbolRewriter appends standard Japanese symbols, brackets, arrows, and
// mathematical marks when the user types common symbol readings (for example
// かっこ, まる, やじるし, ほし). Symbols already present are not duplicated.
type SymbolRewriter struct{}

var symbolTable = map[string][]string{
	"かっこ":   {"（）", "「」", "『』", "【】", "〔〕", "〈〉", "《》"},
	"まる":    {"○", "●", "◎", "◯"},
	"くろまる":  {"●", "⚫"},
	"しろまる":  {"○", "◯"},
	"しかく":   {"□", "■", "◇", "◆"},
	"さんかく":  {"△", "▲", "▽", "▼"},
	"やじるし":  {"→", "←", "↑", "↓", "↔", "⇒", "⇐"},
	"みぎ":    {"→", "⇒"},
	"ひだり":   {"←", "⇐"},
	"うえ":    {"↑", "⇑"},
	"した":    {"↓", "⇓"},
	"ほし":    {"☆", "★"},
	"はーと":   {"♡", "♥"},
	"てん":    {"・", "…", "‥"},
	"さんてん":  {"…", "・・・"},
	"なみ":    {"〜", "～"},
	"こめ":    {"※"},
	"こめじるし": {"※"},
	"ばつ":    {"×", "✕"},
	"ぷらす":   {"＋", "+"},
	"まいなす":  {"－", "-"},
	"かける":   {"×", "＊"},
	"わる":    {"÷", "／"},
	"いこーる":  {"＝", "="},
	"ぱーせんと": {"％", "%"},
	"あっと":   {"＠", "@"},
	"しゃーぷ":  {"＃", "#"},
	"ゆうびん":  {"〒"},
	"えん":    {"￥", "¥"},
	"どる":    {"＄", "$"},
	"ど":     {"°", "℃"},
	"ちぇっく":  {"✓", "✔"},
	"むげん":   {"∞"},
	"おんぷ":   {"♪", "♫"},
}

// insertAuxCandidates injects deduplicated auxiliary candidates (symbols,
// dates, times) into candidates after the first keepPrefix entries while
// preserving required whole-reading hiragana/katakana fallbacks and never
// exceeding max.
func insertAuxCandidates(reading string, candidates []JapaneseCandidate, extras []string, keepPrefix, max int) []JapaneseCandidate {
	if len(extras) == 0 || max <= 0 {
		return candidates
	}
	seen := make(map[string]struct{}, len(candidates)+len(extras))
	for _, c := range candidates {
		seen[c.Surface] = struct{}{}
	}
	var fresh []JapaneseCandidate
	for _, s := range extras {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		fresh = append(fresh, JapaneseCandidate{
			Surface:  s,
			Reading:  reading,
			HasCost:  false,
			Unlisted: true,
		})
	}
	if len(fresh) == 0 {
		return candidates
	}
	if len(candidates)+len(fresh) <= max && len(candidates) <= keepPrefix {
		return append(candidates, fresh...)
	}
	if keepPrefix > len(candidates) {
		keepPrefix = len(candidates)
	}
	kata := ja.HiraganaToKatakana(reading)
	// Preserve any required hiragana/katakana candidates that sit beyond
	// keepPrefix so truncating tail entries never drops the kana budget.
	var tailKana []JapaneseCandidate
	var tailOther []JapaneseCandidate
	for _, c := range candidates[keepPrefix:] {
		if c.Surface == reading || c.Surface == kata {
			tailKana = append(tailKana, c)
		} else {
			tailOther = append(tailOther, c)
		}
	}
	out := make([]JapaneseCandidate, 0, max)
	out = append(out, candidates[:keepPrefix]...)
	// Reserve room for tailKana before inserting fresh auxiliaries.
	availForFresh := max - len(out) - len(tailKana)
	if availForFresh < 0 {
		availForFresh = 0
	}
	if len(fresh) > availForFresh {
		fresh = fresh[:availForFresh]
	}
	out = append(out, fresh...)
	for _, c := range tailOther {
		if len(out)+len(tailKana) >= max {
			break
		}
		out = append(out, c)
	}
	for _, c := range tailKana {
		if len(out) >= max {
			break
		}
		out = append(out, c)
	}
	return out
}

func (SymbolRewriter) Rewrite(reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	syms := symbolTable[reading]
	if len(syms) == 0 || max <= 0 {
		return candidates
	}
	return insertAuxCandidates(reading, candidates, syms, 3, max)
}

// HalfWidthKatakanaRewriter appends a half-width katakana candidate at the end
// when room remains within max and the half-width form differs from existing
// candidates.
type HalfWidthKatakanaRewriter struct{}

func (HalfWidthKatakanaRewriter) Rewrite(reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	if reading == "" || max <= 0 || len(candidates) >= max {
		return candidates
	}
	hw := ja.ToHalfWidthKatakana(reading)
	if hw == "" || hw == reading {
		return candidates
	}
	for _, c := range candidates {
		if c.Surface == hw {
			return candidates
		}
	}
	return append(candidates, JapaneseCandidate{
		Surface:  hw,
		Reading:  reading,
		HasCost:  false,
		Unlisted: true,
	})
}

// DateTimeRewriter appends formatted date, Japanese era, and time candidates
// for common temporal readings (きょう, あした, きのう, あさって, いま, ことし,
// らいねん, きょねん). Now defaults to time.Now and may be injected for tests.
type DateTimeRewriter struct {
	Now func() time.Time
}

func formatJapaneseEraYear(year int) string {
	if year >= 2019 {
		n := year - 2018
		if n == 1 {
			return "令和元年"
		}
		return fmt.Sprintf("令和%d年", n)
	}
	return ""
}

func formatJapaneseEraDate(t time.Time) string {
	if t.Year() > 2019 || (t.Year() == 2019 && t.Month() >= time.May) {
		return fmt.Sprintf("%s%d月%d日", formatJapaneseEraYear(t.Year()), int(t.Month()), t.Day())
	}
	return ""
}

func (d DateTimeRewriter) Rewrite(reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	if max <= 0 {
		return candidates
	}
	switch reading {
	case "きょう", "ほんじつ", "あした", "あす", "きのう", "さくじつ", "あさって",
		"いま", "じかん", "じこく", "ことし", "らいねん", "きょねん", "さくねん":
	default:
		return candidates
	}

	nowFn := d.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	var extras []string
	switch reading {
	case "きょう", "ほんじつ":
		extras = append(extras,
			fmt.Sprintf("%d年%d月%d日", now.Year(), int(now.Month()), now.Day()),
			now.Format("2006/01/02"),
		)
		if era := formatJapaneseEraDate(now); era != "" {
			extras = append(extras, era)
		}
	case "あした", "あす":
		t := now.AddDate(0, 0, 1)
		extras = append(extras,
			fmt.Sprintf("%d年%d月%d日", t.Year(), int(t.Month()), t.Day()),
			t.Format("2006/01/02"),
		)
	case "きのう", "さくじつ":
		t := now.AddDate(0, 0, -1)
		extras = append(extras,
			fmt.Sprintf("%d年%d月%d日", t.Year(), int(t.Month()), t.Day()),
			t.Format("2006/01/02"),
		)
	case "あさって":
		t := now.AddDate(0, 0, 2)
		extras = append(extras,
			fmt.Sprintf("%d年%d月%d日", t.Year(), int(t.Month()), t.Day()),
			t.Format("2006/01/02"),
		)
	case "いま", "じかん", "じこく":
		extras = append(extras,
			now.Format("15:04"),
			fmt.Sprintf("%d時%d分", now.Hour(), now.Minute()),
		)
	case "ことし":
		extras = append(extras, fmt.Sprintf("%d年", now.Year()))
		if era := formatJapaneseEraYear(now.Year()); era != "" {
			extras = append(extras, era)
		}
	case "らいねん":
		y := now.Year() + 1
		extras = append(extras, fmt.Sprintf("%d年", y))
		if era := formatJapaneseEraYear(y); era != "" {
			extras = append(extras, era)
		}
	case "きょねん", "さくねん":
		y := now.Year() - 1
		extras = append(extras, fmt.Sprintf("%d年", y))
		if era := formatJapaneseEraYear(y); era != "" {
			extras = append(extras, era)
		}
	}
	return insertAuxCandidates(reading, candidates, extras, 3, max)
}
