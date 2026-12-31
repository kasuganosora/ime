package japanese

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
)

const (
	// collocationMaxMargin limits reranking to candidates whose Viterbi cost is
	// close to top-1 (in the azooKey scale=500 domain, 3400 ≈ 6.8 log-prob units),
	// so lexical collocations only resolve genuinely close same-POS homophones
	// and never promote implausible segmentations.
	collocationMaxMargin  int64 = 3400
	collocationMatchBonus int64 = 2900
	collocationMaxBonus   int64 = 5800
)

// CollocationRewriter resolves close-cost same-POS homophones (such as
// 測る/図る/計る, 閉める/占める/締める, 読む/呼ぶ, 着く/付く, 撮る/取る,
// 書く/描く, 治る/直る, 聞く/効く, 着る/切る, 弾く/引く, 公園/公演) using general
// Japanese object-verb and modifier-head lexical collocations, both within a
// single utterance and across sequential clause commits.
type CollocationRewriter struct{}

var collocationParticles = map[string]struct{}{
	"を":  {},
	"が":  {},
	"に":  {},
	"へ":  {},
	"で":  {},
	"は":  {},
	"も":  {},
	"の":  {},
	"と":  {},
	"から": {},
	"まで": {},
}

// forwardCollocations maps an object/modifier surface (left segment) to
// preferred head/verb surface prefixes (right segment, adjacent or bridged by
// a single case/topic particle).
var forwardCollocations = map[string][]string{
	// 測る / 計る / 図る (はかる)
	"体温":  {"測"},
	"気温":  {"測"},
	"血圧":  {"測"},
	"体重":  {"測"},
	"身長":  {"測"},
	"距離":  {"測"},
	"長さ":  {"測"},
	"高さ":  {"測"},
	"重さ":  {"測"},
	"深さ":  {"測"},
	"広さ":  {"測"},
	"サイズ": {"測"},
	"寸法":  {"測"},
	"湿度":  {"測"},
	"速度":  {"測"},
	"面積":  {"測"},
	"体積":  {"測"},
	"脈":   {"測", "診"},
	"タイム": {"計"},
	"改善":  {"図"},
	"解決":  {"図"},
	"向上":  {"図"},
	"発展":  {"図"},
	"充実":  {"図"},
	"効率化": {"図"},
	"合理化": {"図"},
	"安全":  {"図"},
	"安定":  {"図"},
	"協力":  {"図"},
	"連携":  {"図"},
	"調和":  {"図"},
	"均衡":  {"図"},

	// 閉める / 締める / 占める (しめる)
	"窓":      {"閉", "開"},
	"ドア":     {"閉", "開"},
	"扉":      {"閉", "開"},
	"戸":      {"閉", "開"},
	"ふすま":    {"閉", "開"},
	"障子":     {"閉", "開"},
	"カーテン":   {"閉", "開"},
	"シャッター":  {"閉", "開"},
	"蓋":      {"閉", "開"},
	"ふた":     {"閉", "開"},
	"門":      {"閉", "開"},
	"店":      {"閉", "開"},
	"ベルト":    {"締"},
	"シートベルト": {"締"},
	"ネクタイ":   {"締"},
	"紐":      {"締"},
	"ひも":     {"締"},
	"ねじ":     {"締"},
	"ネジ":     {"締"},
	"ボルト":    {"締"},
	"帯":      {"締"},
	"割合":     {"占"},
	"比率":     {"占"},
	"シェア":    {"占"},
	"大半":     {"占"},
	"過半数":    {"占"},
	"上位":     {"占"},
	"首位":     {"占"},

	// 読む / 呼ぶ (よんで)
	"本":     {"読", "書"},
	"新聞":    {"読", "載"},
	"雑誌":    {"読", "載"},
	"漫画":    {"読", "描"},
	"マンガ":   {"読", "描"},
	"記事":    {"読", "書", "載"},
	"手紙":    {"読", "書"},
	"メール":   {"読", "書"},
	"小説":    {"読", "書"},
	"論文":    {"読", "書"},
	"資料":    {"読"},
	"説明書":   {"読"},
	"マニュアル": {"読"},
	"教科書":   {"読", "載"},
	"辞書":    {"読", "載", "引"},
	"辞典":    {"読", "載", "引"},
	"漢字":    {"読", "書"},
	"文字":    {"読", "書"},
	"文章":    {"読", "書"},
	"これ":    {"読"},
	"それ":    {"読"},
	"あれ":    {"読"},
	"ページ":   {"読", "載"},
	"コメント":  {"読", "書"},
	"メッセージ": {"読", "書"},
	"ログ":    {"読"},
	"コード":   {"読", "書"},
	"空気":    {"読"},
	"タクシー":  {"呼", "乗"},
	"救急車":   {"呼"},
	"医者":    {"呼", "診"},
	"警察":    {"呼"},
	"助け":    {"呼"},

	// 着く / 付く (つく)
	"空港":  {"着"},
	"駅":   {"着"},
	"家":   {"着"},
	"自宅":  {"着"},
	"会社":  {"着"},
	"学校":  {"着"},
	"ホテル": {"着"},
	"病院":  {"着"},
	"会場":  {"着"},
	"目的地": {"着"},
	"現地":  {"着"},
	"港":   {"着"},
	"火":   {"付"},
	"電気":  {"付", "消"},
	"明かり": {"付", "消"},
	"汚れ":  {"付"},
	"しみ":  {"付"},
	"跡":   {"付"},
	"臭い":  {"付"},
	"におい": {"付"},
	"癖":   {"付", "直"},
	"自信":  {"付"},
	"体力":  {"付"},
	"条件":  {"付"},
	"保証":  {"付"},
	"おまけ": {"付"},
	"印":   {"付"},
	"見当":  {"付"},
	"決着":  {"付"},

	// 撮る / 取る (とる)
	"写真":   {"撮"},
	"動画":   {"撮"},
	"ビデオ":  {"撮"},
	"記念写真": {"撮"},
	"自撮り":  {"撮"},
	"映像":   {"撮"},
	"メモ":   {"取", "書"},
	"ノート":  {"取", "書"},
	"連絡":   {"取"},
	"予約":   {"取"},
	"資格":   {"取"},
	"免許":   {"取"},
	"休み":   {"取"},
	"休暇":   {"取"},
	"休憩":   {"取"},
	"睡眠":   {"取"},
	"バランス": {"取"},
	"責任":   {"取"},

	// 書く / 描く (かく)
	"日記":   {"書"},
	"住所":   {"書"},
	"履歴書":  {"書"},
	"レポート": {"書"},
	"書類":   {"書"},
	"返事":   {"書"},
	"サイン":  {"書"},
	"絵":    {"描"},
	"イラスト": {"描"},
	"似顔絵":  {"描"},
	"風景":   {"描"},
	"未来":   {"描"},

	// 治る・治す / 直る・直す (なおる・なおす)
	"病気":   {"治"},
	"風邪":   {"治", "引"},
	"けが":   {"治"},
	"怪我":   {"治"},
	"傷":    {"治", "付"},
	"熱":    {"治", "測"},
	"咳":    {"治"},
	"頭痛":   {"治"},
	"腹痛":   {"治"},
	"腰痛":   {"治"},
	"痛み":   {"治"},
	"症状":   {"治"},
	"虫歯":   {"治"},
	"骨折":   {"治"},
	"機械":   {"直"},
	"パソコン": {"直"},
	"スマホ":  {"直"},
	"自転車":  {"直", "乗"},
	"時計":   {"直"},
	"故障":   {"直"},
	"バグ":   {"直"},
	"エラー":  {"直"},
	"不具合":  {"直"},
	"誤字":   {"直"},
	"間違い":  {"直"},
	"ミス":   {"直"},
	"姿勢":   {"直"},
	"機嫌":   {"直"},

	// 効く / 聴く / 聞く (きく)
	"薬":    {"効", "飲"},
	"エアコン": {"効"},
	"冷房":   {"効"},
	"暖房":   {"効"},
	"ブレーキ": {"効"},
	"わさび":  {"効"},
	"スパイス": {"効"},
	"機転":   {"効"},
	"融通":   {"効"},
	"音楽":   {"聴"},
	"曲":    {"聴", "弾"},
	"歌":    {"聴"},
	"演奏":   {"聴"},
	"質問":   {"聞", "答"},
	"意見":   {"聞"},
	"噂":    {"聞"},

	// 着る / 切る (きる)
	"服":     {"着", "脱", "洗濯"},
	"洋服":    {"着", "脱"},
	"着物":    {"着", "脱"},
	"スーツ":   {"着", "脱"},
	"コート":   {"着", "脱"},
	"シャツ":   {"着", "脱", "洗濯"},
	"Tシャツ":  {"着", "脱", "洗濯"},
	"ジャケット": {"着", "脱"},
	"セーター":  {"着", "脱"},
	"パジャマ":  {"着", "脱"},
	"制服":    {"着", "脱"},
	"ドレス":   {"着"},
	"野菜":    {"切"},
	"肉":     {"切", "焼", "挽"},
	"髪":     {"切"},
	"前髪":    {"切"},
	"爪":     {"切"},
	"紙":     {"切"},
	"テープ":   {"切"},
	"電源":    {"切", "入"},
	"スイッチ":  {"切", "入"},

	// 弾く / 引く / 挽く (ひく)
	"ピアノ":    {"弾"},
	"ギター":    {"弾"},
	"バイオリン":  {"弾"},
	"ヴァイオリン": {"弾"},
	"チェロ":    {"弾"},
	"ウクレレ":   {"弾"},
	"ハープ":    {"弾"},
	"琴":      {"弾"},
	"三味線":    {"弾"},
	"弦":      {"弾"},
	"楽器":     {"弾"},
	"線":      {"引"},
	"下線":     {"引"},
	"くじ":     {"引"},
	"おみくじ":   {"引"},
	"幕":      {"引"},
	"注意":     {"引"},
	"コーヒー豆":  {"挽"},
	"豆":      {"挽"},

	// 履く / 掃く / 吐く (はく)
	"靴":     {"履"},
	"スニーカー": {"履"},
	"ブーツ":   {"履"},
	"サンダル":  {"履"},
	"スリッパ":  {"履"},
	"靴下":    {"履"},
	"ズボン":   {"履"},
	"パンツ":   {"履"},
	"スカート":  {"履"},
	"ジーンズ":  {"履"},
	"床":     {"掃"},
	"玄関":    {"掃"},
	"落ち葉":   {"掃"},
	"ため息":   {"吐"},
	"弱音":    {"吐"},
	"本音":    {"吐"},

	// 答える / 応える (こたえる)
	"問題":    {"答"},
	"クイズ":   {"答"},
	"アンケート": {"答"},
	"問い":    {"答"},
	"期待":    {"応"},
	"要望":    {"応"},
	"声援":    {"応"},
	"リクエスト": {"応"},
	"ニーズ":   {"応"},
	"要求":    {"応"},

	// 乗る / 載る (のる)
	"電車":      {"乗"},
	"バス":      {"乗"},
	"新幹線":     {"乗"},
	"飛行機":     {"乗"},
	"バイク":     {"乗"},
	"エレベーター":  {"乗"},
	"エスカレーター": {"乗"},
	"リスト":     {"載"},
	"一覧":      {"載"},
	"表紙":      {"載"},

	// 観る (みる)
	"映画":    {"観", "撮"},
	"舞台":    {"観"},
	"演劇":    {"観"},
	"試合":    {"観"},
	"ライブ":   {"観"},
	"コンサート": {"観", "聴"},
	"夜景":    {"観"},
}

// reverseCollocations resolves left-segment noun homophones from an
// unambiguous right-segment predicate (for example 公園 vs 公演 + 散歩).
// Merged into collocationsByLeft at init() so hot-path lookup is O(1).
var reverseCollocations = map[string][]string{
	"散歩":    {"公園", "川沿い", "海辺", "道", "犬"},
	"ジョギング": {"公園", "川沿い", "道"},
	"ベンチ":   {"公園"},
	"咲":     {"花", "桜", "梅"},
	"鳴":     {"鐘", "ベル", "電話", "鳥", "雷", "虫"},
	"降":     {"雨", "雪", "雹", "霧"},
	"吹":     {"風", "笛", "口笛"},
	"出席":    {"会議", "式", "授業"},
}

var collocationsByLeft map[string][]string

func init() {
	collocationsByLeft = make(map[string][]string, len(forwardCollocations)+32)
	for left, rights := range forwardCollocations {
		cp := make([]string, len(rights))
		copy(cp, rights)
		collocationsByLeft[left] = cp
	}
	for rightPfx, lefts := range reverseCollocations {
		for _, left := range lefts {
			existing := collocationsByLeft[left]
			dup := false
			for _, e := range existing {
				if e == rightPfx {
					dup = true
					break
				}
			}
			if !dup {
				collocationsByLeft[left] = append(existing, rightPfx)
			}
		}
	}
}

var stripParticles = []string{"から", "まで", "を", "が", "に", "へ", "で", "は", "も", "の", "と"}

func trimTrailingParticle(s string) string {
	for _, p := range stripParticles {
		if len(s) > len(p) && strings.HasSuffix(s, p) {
			return s[:len(s)-len(p)]
		}
	}
	return s
}

func trimLeadingParticle(s string) string {
	for _, p := range stripParticles {
		if len(s) > len(p) && strings.HasPrefix(s, p) {
			return s[len(p):]
		}
	}
	return s
}

func extractPrevCollocationPrefixes(prevSurface string) []string {
	if prevSurface == "" {
		return nil
	}
	trimmed := trimTrailingParticle(prevSurface)
	if trimmed == "" {
		return nil
	}
	if p := collocationsByLeft[trimmed]; len(p) > 0 {
		return p
	}
	for _, k := range trailingContextKeys(trimmed) {
		if p := collocationsByLeft[k]; len(p) > 0 {
			return p
		}
	}
	if r, sz := utf8.DecodeLastRuneInString(trimmed); sz > 0 && unicode.Is(unicode.Han, r) {
		if p := collocationsByLeft[trimmed[len(trimmed)-sz:]]; len(p) > 0 {
			return p
		}
	}
	return nil
}

func crossContextBonus(prevPrefixes []string, c JapaneseCandidate) int64 {
	if len(prevPrefixes) == 0 {
		return 0
	}
	var right string
	if len(c.Segments) > 0 {
		idx := 0
		if _, isParticle := collocationParticles[c.Segments[0].Surface]; isParticle && len(c.Segments) > 1 {
			idx = 1
		}
		right = trimLeadingParticle(c.Segments[idx].Surface)
	} else {
		right = trimLeadingParticle(c.Surface)
	}
	if right == "" {
		return 0
	}
	for _, pfx := range prevPrefixes {
		if strings.HasPrefix(right, pfx) {
			return collocationMatchBonus
		}
	}
	return 0
}

func collocationBonus(segs []ja.Segment) int64 {
	if len(segs) < 2 {
		return 0
	}
	var bonus int64
	for i := 0; i < len(segs)-1; i++ {
		left := trimTrailingParticle(segs[i].Surface)
		if left == "" {
			continue
		}
		prefixes := collocationsByLeft[left]
		if len(prefixes) == 0 {
			continue
		}
		j := i + 1
		if _, isParticle := collocationParticles[segs[j].Surface]; isParticle && j+1 < len(segs) {
			j++
		}
		right := trimLeadingParticle(segs[j].Surface)
		if right == "" {
			continue
		}
		for _, pfx := range prefixes {
			if strings.HasPrefix(right, pfx) {
				bonus += collocationMatchBonus
				break
			}
		}
		if bonus >= collocationMaxBonus {
			return collocationMaxBonus
		}
	}
	return bonus
}

func (rw CollocationRewriter) Rewrite(reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	return rw.RewriteWithContext("", reading, candidates, max)
}

func (CollocationRewriter) RewriteWithContext(prevSurface, _ string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	if len(candidates) < 2 || max <= 0 {
		return candidates
	}
	if !candidates[0].HasCost {
		return candidates
	}
	baseCost := candidates[0].Cost
	prevPrefixes := extractPrevCollocationPrefixes(prevSurface)

	type scored struct {
		idx       int
		effCost   int64
		hasBonus  bool
		eligible  bool
		candidate JapaneseCandidate
	}
	var stackItems [MaxCandidateLimit]scored
	var items []scored
	if len(candidates) <= len(stackItems) {
		items = stackItems[:len(candidates)]
	} else {
		items = make([]scored, len(candidates))
	}

	anyBonus := false
	for i, c := range candidates {
		sc := scored{idx: i, effCost: c.Cost, candidate: c}
		if c.HasCost && (len(c.Segments) >= 2 || len(prevPrefixes) > 0) && c.Cost-baseCost <= collocationMaxMargin {
			sc.eligible = true
			b := collocationBonus(c.Segments) + crossContextBonus(prevPrefixes, c)
			if b > collocationMaxBonus {
				b = collocationMaxBonus
			}
			if b > 0 {
				sc.effCost = c.Cost - b
				sc.hasBonus = true
				anyBonus = true
			}
		}
		items[i] = sc
	}
	if !anyBonus {
		return candidates
	}

	// Stable-reorder only the eligible near-top-1 candidates by effective cost,
	// leaving non-eligible (distant or synthesized kana) candidates at their
	// original positions.
	var stackPos [MaxCandidateLimit]int
	var stackElig [MaxCandidateLimit]scored
	var eligiblePos []int
	var eligibleItems []scored
	if len(items) <= len(stackPos) {
		eligiblePos = stackPos[:0]
		eligibleItems = stackElig[:0]
	} else {
		eligiblePos = make([]int, 0, len(items))
		eligibleItems = make([]scored, 0, len(items))
	}
	for i, it := range items {
		if it.eligible {
			eligiblePos = append(eligiblePos, i)
			eligibleItems = append(eligibleItems, it)
		}
	}
	sort.SliceStable(eligibleItems, func(i, j int) bool {
		return eligibleItems[i].effCost < eligibleItems[j].effCost
	})

	limit := len(candidates)
	if limit > max {
		limit = max
	}
	out := make([]JapaneseCandidate, len(candidates))
	copy(out, candidates)
	for k, pos := range eligiblePos {
		out[pos] = eligibleItems[k].candidate
	}
	return out[:limit]
}

var (
	_ CandidateRewriter           = CollocationRewriter{}
	_ ContextualCandidateRewriter = CollocationRewriter{}
)
