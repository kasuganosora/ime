package japanese

import "unicode/utf8"

// continuationItem represents one built-in Japanese next-word association with
// its normalized hiragana reading for live contextual prefix completion and
// reading display/learning.
type continuationItem struct {
	Surface string
	Reading string
}

const maxContextSuffixRunes = 12

// trailingContextKeys returns zero-copy UTF-8 suffixes of prev ordered from
// longest to shortest (capped at maxContextSuffixRunes down to 2 runes, plus
// full prev first if longer) so unspaced Japanese surrounding text such as
// "本日はお忙しい中お待たせ" reliably matches trailing words like "お待たせ".
func trailingContextKeys(prev string) []string {
	if prev == "" {
		return nil
	}
	var byteOffs [20]int
	n := 0
	for off := range prev {
		if n < len(byteOffs) {
			byteOffs[n] = off
		}
		n++
	}
	if n == 0 {
		return nil
	}
	if n > len(byteOffs) {
		// prev from extractTrailingJapaneseContext is <= 16 runes; fallback safely.
		runes := []rune(prev)
		rn := len(runes)
		out := make([]string, 0, maxContextSuffixRunes)
		if rn > maxContextSuffixRunes {
			out = append(out, prev)
		}
		startLen := rn
		if startLen > maxContextSuffixRunes {
			startLen = maxContextSuffixRunes
		}
		for L := startLen; L >= 2; L-- {
			out = append(out, string(runes[rn-L:]))
		}
		if rn == 1 {
			out = append(out, prev)
		}
		return out
	}

	out := make([]string, 0, min(n, maxContextSuffixRunes)+1)
	if n > maxContextSuffixRunes {
		out = append(out, prev)
	}
	startLen := n
	if startLen > maxContextSuffixRunes {
		startLen = maxContextSuffixRunes
	}
	for L := startLen; L >= 2; L-- {
		out = append(out, prev[byteOffs[n-L]:])
	}
	if n == 1 && utf8.RuneCountInString(prev) == 1 {
		out = append(out, prev)
	}
	return out
}

// jaCommonContinuations maps trailing Japanese words/stems to high-frequency
// natural continuations across greetings, business keigo, daily conversation,
// geography/transport, time, and software/AI terminology.
var jaCommonContinuations = map[string][]continuationItem{
	// Greetings & everyday polite expressions
	"よろしく": {
		{Surface: "お願いします", Reading: "おねがいします"},
		{Surface: "お願いいたします", Reading: "おねがいいたします"},
		{Surface: "お願い申し上げます", Reading: "おねがいもうしあげます"},
		{Surface: "どうぞ", Reading: "どうぞ"},
	},
	"よろしくお願い": {
		{Surface: "いたします", Reading: "いたします"},
		{Surface: "します", Reading: "します"},
		{Surface: "申し上げます", Reading: "もうしあげます"},
	},
	"ありがとう": {
		{Surface: "ございます", Reading: "ございます"},
		{Surface: "ございました", Reading: "ございました"},
	},
	"おはよう": {
		{Surface: "ございます", Reading: "ございます"},
	},
	"お疲れ": {
		{Surface: "様です", Reading: "さまです"},
		{Surface: "様でした", Reading: "さまでした"},
		{Surface: "さまです", Reading: "さまです"},
	},
	"お疲れ様": {
		{Surface: "です", Reading: "です"},
		{Surface: "でした", Reading: "でした"},
		{Surface: "でございます", Reading: "でございます"},
	},
	"お疲れさま": {
		{Surface: "です", Reading: "です"},
		{Surface: "でした", Reading: "でした"},
	},
	"おつかれ": {
		{Surface: "様です", Reading: "さまです"},
		{Surface: "様でした", Reading: "さまでした"},
	},
	"お世話": {
		{Surface: "になっております", Reading: "になっております"},
		{Surface: "になります", Reading: "になります"},
		{Surface: "になりました", Reading: "になりました"},
	},
	"お世話に": {
		{Surface: "なっております", Reading: "なっております"},
		{Surface: "なります", Reading: "なります"},
		{Surface: "なりました", Reading: "なりました"},
	},
	"いつも": {
		{Surface: "お世話になっております", Reading: "おせわになっております"},
		{Surface: "ありがとうございます", Reading: "ありがとうございます"},
	},
	"引き続き": {
		{Surface: "よろしくお願いいたします", Reading: "よろしくおねがいいたします"},
		{Surface: "よろしくお願いします", Reading: "よろしくおねがいします"},
		{Surface: "どうぞよろしくお願いいたします", Reading: "どうぞよろしくおねがいいたします"},
	},
	"何卒": {
		{Surface: "よろしくお願いいたします", Reading: "よろしくおねがいいたします"},
		{Surface: "よろしくお願い申し上げます", Reading: "よろしくおねがいもうしあげます"},
		{Surface: "ご容赦ください", Reading: "ごようしゃください"},
	},
	"どうぞ": {
		{Surface: "よろしくお願いいたします", Reading: "よろしくおねがいいたします"},
		{Surface: "よろしくお願いします", Reading: "よろしくおねがいします"},
	},

	// Business email, requests & apologies
	"ご確認": {
		{Surface: "ください", Reading: "ください"},
		{Surface: "お願いします", Reading: "おねがいします"},
		{Surface: "お願いいたします", Reading: "おねがいいたします"},
		{Surface: "のほど", Reading: "のほど"},
		{Surface: "よろしくお願いいたします", Reading: "よろしくおねがいいたします"},
	},
	"ご連絡": {
		{Surface: "ください", Reading: "ください"},
		{Surface: "ありがとうございます", Reading: "ありがとうございます"},
		{Surface: "いたします", Reading: "いたします"},
		{Surface: "いただけますと幸いです", Reading: "いただけますとさいわいです"},
	},
	"ご検討": {
		{Surface: "ください", Reading: "ください"},
		{Surface: "のほど", Reading: "のほど"},
		{Surface: "よろしくお願いいたします", Reading: "よろしくおねがいいたします"},
	},
	"ご対応": {
		{Surface: "ありがとうございます", Reading: "ありがとうございます"},
		{Surface: "お願いします", Reading: "おねがいします"},
		{Surface: "いただきありがとうございます", Reading: "いただきありがとうございます"},
	},
	"ご返信": {
		{Surface: "ありがとうございます", Reading: "ありがとうございます"},
		{Surface: "お待ちしております", Reading: "おまちしております"},
	},
	"ご協力": {
		{Surface: "ありがとうございます", Reading: "ありがとうございます"},
		{Surface: "お願いいたします", Reading: "おねがいいたします"},
	},
	"ご教示": {
		{Surface: "ください", Reading: "ください"},
		{Surface: "いただけますでしょうか", Reading: "いただけますでしょうか"},
	},
	"お問い合わせ": {
		{Surface: "ください", Reading: "ください"},
		{Surface: "ありがとうございます", Reading: "ありがとうございます"},
	},
	"お手数": {
		{Surface: "をおかけしますが", Reading: "をおかけしますが"},
		{Surface: "ですが", Reading: "ですが"},
		{Surface: "をおかけいたしますが", Reading: "をおかけいたしますが"},
	},
	"お手数を": {
		{Surface: "おかけしますが", Reading: "おかけしますが"},
		{Surface: "おかけいたしますが", Reading: "おかけいたしますが"},
	},
	"ご迷惑": {
		{Surface: "をおかけします", Reading: "をおかけします"},
		{Surface: "をおかけして", Reading: "をおかけして"},
		{Surface: "をおかけしております", Reading: "をおかけしております"},
	},
	"ご不便": {
		{Surface: "をおかけします", Reading: "をおかけします"},
		{Surface: "をおかけしております", Reading: "をおかけしております"},
	},
	"恐れ": {
		{Surface: "入りますが", Reading: "いりますが"},
		{Surface: "入ります", Reading: "いります"},
	},
	"恐れ入り": {
		{Surface: "ますが", Reading: "ますが"},
		{Surface: "ます", Reading: "ます"},
	},
	"申し訳": {
		{Surface: "ございません", Reading: "ございません"},
		{Surface: "ありません", Reading: "ありません"},
		{Surface: "ございませんでした", Reading: "ございませんでした"},
	},
	"お願い": {
		{Surface: "します", Reading: "します"},
		{Surface: "いたします", Reading: "いたします"},
		{Surface: "申し上げます", Reading: "もうしあげます"},
	},
	"失礼": {
		{Surface: "いたします", Reading: "いたします"},
		{Surface: "します", Reading: "します"},
		{Surface: "しました", Reading: "しました"},
	},
	"お待たせ": {
		{Surface: "しました", Reading: "しました"},
		{Surface: "いたしました", Reading: "いたしました"},
		{Surface: "しております", Reading: "しております"},
	},
	"ご無沙汰": {
		{Surface: "しております", Reading: "しております"},
		{Surface: "いたしております", Reading: "いたしております"},
	},
	"承知": {
		{Surface: "いたしました", Reading: "いたしました"},
		{Surface: "しました", Reading: "しました"},
	},
	"了解": {
		{Surface: "しました", Reading: "しました"},
		{Surface: "です", Reading: "です"},
		{Surface: "いたしました", Reading: "いたしました"},
	},
	"かしこまり": {
		{Surface: "ました", Reading: "ました"},
	},
	"お待ち": {
		{Surface: "しております", Reading: "しております"},
		{Surface: "ください", Reading: "ください"},
	},
	"お気をつけ": {
		{Surface: "ください", Reading: "ください"},
	},
	"ご自愛": {
		{Surface: "ください", Reading: "ください"},
	},
	"添付": {
		{Surface: "ファイル", Reading: "ふぁいる"},
		{Surface: "資料", Reading: "しりょう"},
		{Surface: "いたします", Reading: "いたします"},
	},
	"問題": {
		{Surface: "ありません", Reading: "ありません"},
		{Surface: "ございません", Reading: "ございません"},
		{Surface: "ないです", Reading: "ないです"},
	},
	"大丈夫": {
		{Surface: "です", Reading: "です"},
		{Surface: "でしょうか", Reading: "でしょうか"},
		{Surface: "ですか", Reading: "ですか"},
	},
	"間違い": {
		{Surface: "ありません", Reading: "ありません"},
		{Surface: "ございません", Reading: "ございません"},
	},
	"相違": {
		{Surface: "ございません", Reading: "ございません"},
		{Surface: "ありません", Reading: "ありません"},
	},
	"差し支え": {
		{Surface: "なければ", Reading: "なければ"},
	},

	// Places, transport & time
	"東京": {
		{Surface: "都", Reading: "と"},
		{Surface: "駅", Reading: "えき"},
		{Surface: "大学", Reading: "だいがく"},
		{Surface: "タワー", Reading: "たわー"},
	},
	"大阪": {
		{Surface: "府", Reading: "ふ"},
		{Surface: "市", Reading: "し"},
		{Surface: "駅", Reading: "えき"},
		{Surface: "大学", Reading: "だいがく"},
	},
	"京都": {
		{Surface: "府", Reading: "ふ"},
		{Surface: "市", Reading: "し"},
		{Surface: "駅", Reading: "えき"},
		{Surface: "大学", Reading: "だいがく"},
	},
	"北海道": {
		{Surface: "札幌市", Reading: "さっぽろし"},
		{Surface: "旅行", Reading: "りょこう"},
	},
	"日本": {
		{Surface: "語", Reading: "ご"},
		{Surface: "人", Reading: "じん"},
		{Surface: "国内", Reading: "こくない"},
		{Surface: "政府", Reading: "せいふ"},
	},
	"新幹線": {
		{Surface: "で", Reading: "で"},
		{Surface: "駅", Reading: "えき"},
		{Surface: "に乗っ", Reading: "にのっ"},
	},
	"電車": {
		{Surface: "で", Reading: "で"},
		{Surface: "に乗っ", Reading: "にのっ"},
		{Surface: "が遅れ", Reading: "がおくれ"},
	},
	"明日": {
		{Surface: "は", Reading: "は"},
		{Surface: "の", Reading: "の"},
		{Surface: "から", Reading: "から"},
	},
	"今日": {
		{Surface: "は", Reading: "は"},
		{Surface: "の", Reading: "の"},
		{Surface: "中に", Reading: "じゅうに"},
	},
	"来週": {
		{Surface: "の", Reading: "の"},
		{Surface: "は", Reading: "は"},
	},
	"今週": {
		{Surface: "の", Reading: "の"},
		{Surface: "末", Reading: "まつ"},
		{Surface: "中に", Reading: "ちゅうに"},
	},
	"本日": {
		{Surface: "は", Reading: "は"},
		{Surface: "中に", Reading: "じゅうに"},
		{Surface: "も", Reading: "も"},
	},

	// Technology, software & AI compounds
	"人工": {
		{Surface: "知能", Reading: "ちのう"},
	},
	"自然": {
		{Surface: "言語処理", Reading: "げんごしょり"},
		{Surface: "環境", Reading: "かんきょう"},
		{Surface: "現象", Reading: "げんしょう"},
	},
	"機械": {
		{Surface: "学習", Reading: "がくしゅう"},
	},
	"深層": {
		{Surface: "学習", Reading: "がくしゅう"},
	},
	"大規模": {
		{Surface: "言語モデル", Reading: "げんごもでる"},
	},
	"データ": {
		{Surface: "ベース", Reading: "べーす"},
		{Surface: "分析", Reading: "ぶんせき"},
		{Surface: "セット", Reading: "せっと"},
	},
	"システム": {
		{Surface: "開発", Reading: "かいはつ"},
		{Surface: "構成", Reading: "こうせい"},
		{Surface: "設定", Reading: "せってい"},
	},
	"ファイル": {
		{Surface: "を添付", Reading: "をてんぷ"},
		{Surface: "をご確認", Reading: "をごかくにん"},
		{Surface: "名", Reading: "めい"},
	},
	"プログラム": {
		{Surface: "を実行", Reading: "をじっこう"},
		{Surface: "を作成", Reading: "をさくせい"},
	},
	"プル": {
		{Surface: "リクエスト", Reading: "りくえすと"},
	},
	"コード": {
		{Surface: "レビュー", Reading: "れびゅー"},
	},
	"テスト": {
		{Surface: "ケース", Reading: "けーす"},
		{Surface: "コード", Reading: "こーど"},
		{Surface: "結果", Reading: "けっか"},
	},
	"バージョン": {
		{Surface: "アップ", Reading: "あっぷ"},
		{Surface: "管理", Reading: "かんり"},
	},
	"セキュリティ": {
		{Surface: "対策", Reading: "たいさく"},
	},
}

// jaHighFreqPhraseCompletions provides high-certainty conversational/polite
// phrase completions whose multi-morpheme surface may otherwise be split into
// bound stems in MeCab-style unigram dictionaries (e.g. "ござ" -> "ございます").
var jaHighFreqPhraseCompletions = []continuationItem{
	{Surface: "ございます", Reading: "ございます"},
	{Surface: "ございました", Reading: "ございました"},
	{Surface: "ございません", Reading: "ございません"},
	{Surface: "お願いします", Reading: "おねがいします"},
	{Surface: "お願いいたします", Reading: "おねがいいたします"},
	{Surface: "ありがとうございます", Reading: "ありがとうございます"},
	{Surface: "ありがとうございました", Reading: "ありがとうございました"},
	{Surface: "よろしくお願いします", Reading: "よろしくおねがいします"},
	{Surface: "よろしくお願いいたします", Reading: "よろしくおねがいいたします"},
	{Surface: "お世話になっております", Reading: "おせわになっております"},
	{Surface: "お世話になります", Reading: "おせわになります"},
	{Surface: "お疲れ様です", Reading: "おつかれさまです"},
	{Surface: "お疲れ様でした", Reading: "おつかれさまでした"},
	{Surface: "申し訳ございません", Reading: "もうしわけございません"},
	{Surface: "申し訳ありません", Reading: "もうしわけありません"},
	{Surface: "承知いたしました", Reading: "しょうちいたしました"},
	{Surface: "承知しました", Reading: "しょうちしました"},
	{Surface: "失礼いたします", Reading: "しつれいいたします"},
	{Surface: "お待たせしました", Reading: "おまたせしました"},
	{Surface: "ご確認ください", Reading: "ごかくにんください"},
}
