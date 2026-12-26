package imecore

// customdict.go — Rime 兼容的用户自定义词典（custom.dict.yaml）增删改查、自动拼音推导/无空格切分与原子持久化。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultCustomWordWeight = 500000
	CustomWeightTop         = 5000000
	CustomWeightHigh        = 500000
	CustomWeightNormal      = 150000
	CustomWeightLow         = 20000
)

// CustomDictEntry 表示 custom.dict.yaml 中的一条用户自定义词条。
type CustomDictEntry struct {
	Word   string
	Pinyin string
	Weight int // 0 表示 YAML 中省略第 3 列（采用默认权重 150000）；>0 写出为第 3 列整数权重。
}

var customWeightCycle = []int{
	CustomWeightHigh,
	CustomWeightTop,
	CustomWeightNormal,
	CustomWeightLow,
}

// NextCustomWeightPreset 循环切换预设词条优先级权重。
func NextCustomWeightPreset(cur int) int {
	for i, w := range customWeightCycle {
		if cur == w {
			return customWeightCycle[(i+1)%len(customWeightCycle)]
		}
	}
	switch {
	case cur >= 2000000:
		return CustomWeightNormal
	case cur >= 400000:
		return CustomWeightTop
	case cur == 0 || cur >= 80000:
		return CustomWeightLow
	default:
		return CustomWeightHigh
	}
}

// FormatCustomWeightLabel 返回词条权重的中文优先级标签。
func FormatCustomWeightLabel(weight int) string {
	switch {
	case weight >= 2000000:
		return "置顶"
	case weight >= 400000:
		return "优先"
	case weight == 0 || weight >= 80000:
		return "普通"
	default:
		return "补充"
	}
}

// CustomDictPath 返回用户级自定义词典路径 ${XDG_CONFIG_HOME:-~/.config}/imecore/custom.dict.yaml。
func CustomDictPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "imecore", "custom.dict.yaml"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "imecore", "custom.dict.yaml"), nil
}

func stripAccentsAndSeparators(raw string) string {
	var b strings.Builder
	b.Grow(len(raw) + 8)
	for _, r := range raw {
		switch r {
		case 'ā', 'á', 'ǎ', 'à', 'Ā', 'Á', 'Ǎ', 'À':
			b.WriteByte('a')
		case 'ē', 'é', 'ě', 'è', 'ê', 'ế', 'ề', 'Ē', 'É', 'Ě', 'È':
			b.WriteByte('e')
		case 'ī', 'í', 'ǐ', 'ì', 'Ī', 'Í', 'Ǐ', 'Ì':
			b.WriteByte('i')
		case 'ō', 'ó', 'ǒ', 'ò', 'Ō', 'Ó', 'Ǒ', 'Ò':
			b.WriteByte('o')
		case 'ū', 'ú', 'ǔ', 'ù', 'Ū', 'Ú', 'Ǔ', 'Ù':
			b.WriteByte('u')
		case 'ǖ', 'ǘ', 'ǚ', 'ǜ', 'ü', 'Ü', 'Ǖ', 'Ǘ', 'Ǚ', 'Ǜ':
			b.WriteByte('v')
		case 'ń', 'ň', 'ǹ', 'Ń', 'Ň', 'Ǹ':
			b.WriteByte('n')
		case 'ḿ', 'Ḿ':
			b.WriteByte('m')
		case '\'', '’', '-', ',', ';', '/':
			b.WriteByte(' ')
		case '1', '2', '3', '4', '5':
			// 声调数字视作音节结束分隔符（如 "chong2qing4" -> "chong qing"）。
			b.WriteByte(' ')
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return strings.ReplaceAll(b.String(), "u:", "v")
}

func canonicalizeSingleSyllable(s string) (string, bool) {
	ns := NormalizeSyllable(s)
	if ns == "" {
		return "", false
	}
	if ortho := orthographicUmlautOf(ns); ortho != "" && !sylSet[ns] {
		ns = ortho
	}
	if !sylSet[ns] {
		return "", false
	}
	return internSyl(ns), true
}

func extractHanRunes(word string) []rune {
	var out []rune
	for _, r := range word {
		if unicode.Is(unicode.Han, r) {
			out = append(out, r)
		}
	}
	return out
}

func charMatchesSyllable(r rune, syl string, d *Dict) bool {
	if d == nil {
		return false
	}
	ch := string(r)
	if ent, ok := d.LookupWord(ch); ok {
		for _, s := range ent.Syls {
			if s == syl {
				return true
			}
		}
	}
	for _, ent := range d.LookupExact([]string{syl}) {
		if ent.Word == ch {
			return true
		}
	}
	return false
}

func segmentUnspacedPinyin(chunk, word string, d *Dict) ([]string, error) {
	var candidates [][]string
	seen := make(map[string]bool)
	addCand := func(syls []string) {
		if len(syls) == 0 || len(syls) > 32 {
			return
		}
		norm := make([]string, len(syls))
		for i, s := range syls {
			cs, ok := canonicalizeSingleSyllable(s)
			if !ok {
				return
			}
			norm[i] = cs
		}
		key := strings.Join(norm, " ")
		if !seen[key] {
			seen[key] = true
			candidates = append(candidates, norm)
		}
	}

	if cs, ok := canonicalizeSingleSyllable(chunk); ok {
		addCand([]string{cs})
	}
	for _, seg := range segmentSyllablesOptsFull(chunk, false, false, false) {
		if !seg.Partial {
			addCand(seg.Syls)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("无法切分拼音 %q", chunk)
	}

	hanRunes := extractHanRunes(word)
	bestIdx := 0
	bestScore := math.MinInt
	for idx, cand := range candidates {
		score := -len(cand) * 10
		if len(hanRunes) > 0 && len(cand) == len(hanRunes) {
			score += 500
			if d != nil {
				for i, r := range hanRunes {
					if charMatchesSyllable(r, cand[i], d) {
						score += 1000
					}
				}
			}
		}
		if score > bestScore {
			bestScore = score
			bestIdx = idx
		}
	}
	return candidates[bestIdx], nil
}

func asciiRunePinyin(r rune) ([]string, bool) {
	switch unicode.ToLower(r) {
	case 'a':
		return []string{"a"}, true
	case 'b':
		return []string{"bi"}, true
	case 'c':
		return []string{"xi"}, true
	case 'd':
		return []string{"di"}, true
	case 'e':
		return []string{"yi"}, true
	case 'f':
		return []string{"ai", "fu"}, true
	case 'g':
		return []string{"ji"}, true
	case 'h':
		return []string{"ai", "chi"}, true
	case 'i':
		return []string{"ai"}, true
	case 'j':
		return []string{"jie"}, true
	case 'k':
		return []string{"kei"}, true
	case 'l':
		return []string{"ai", "ou"}, true
	case 'm':
		return []string{"ai", "mu"}, true
	case 'n':
		return []string{"en"}, true
	case 'o':
		return []string{"ou"}, true
	case 'p':
		return []string{"pi"}, true
	case 'q':
		return []string{"qiu"}, true
	case 'r':
		return []string{"a"}, true
	case 's':
		return []string{"ai", "si"}, true
	case 't':
		return []string{"ti"}, true
	case 'u':
		return []string{"you"}, true
	case 'v':
		return []string{"wei"}, true
	case 'w':
		return []string{"da", "bu", "liu"}, true
	case 'x':
		return []string{"ai", "ke", "si"}, true
	case 'y':
		return []string{"wai"}, true
	case 'z':
		return []string{"zei"}, true
	case '0':
		return []string{"ling"}, true
	case '1':
		return []string{"yi"}, true
	case '2':
		return []string{"er"}, true
	case '3':
		return []string{"san"}, true
	case '4':
		return []string{"si"}, true
	case '5':
		return []string{"wu"}, true
	case '6':
		return []string{"liu"}, true
	case '7':
		return []string{"qi"}, true
	case '8':
		return []string{"ba"}, true
	case '9':
		return []string{"jiu"}, true
	}
	return nil, false
}

func deriveWordPinyin(word string, d *Dict) (string, error) {
	rs := []rune(word)
	hasHan := false
	pureLetters := true
	for _, r := range rs {
		if unicode.Is(unicode.Han, r) {
			hasHan = true
		}
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			pureLetters = false
		}
	}

	if !hasHan && pureLetters && len(rs) >= 3 {
		lower := strings.ToLower(word)
		if syls, err := segmentUnspacedPinyin(lower, "", d); err == nil && len(syls) <= 16 {
			return strings.Join(syls, " "), nil
		}
		return "", errors.New("纯英文词条请手动填写触发拼音（如 ai 或 ou pen）")
	}

	var out []string
	for i := 0; i < len(rs); {
		r := rs[i]
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			i++
			continue
		}
		if unicode.Is(unicode.Han, r) {
			if d == nil {
				return "", errors.New("词库未就绪，请手动填写拼音")
			}
			hanEnd := i + 1
			for hanEnd < len(rs) && unicode.Is(unicode.Han, rs[hanEnd]) {
				hanEnd++
			}
			matched := false
			maxL := min(8, hanEnd-i)
			for L := maxL; L >= 2; L-- {
				sub := string(rs[i : i+L])
				if ent, ok := d.LookupWord(sub); ok && len(ent.Syls) == L {
					out = append(out, ent.Syls...)
					i += L
					matched = true
					break
				}
			}
			if matched {
				continue
			}
			if ent, ok := d.LookupWord(string(r)); ok && len(ent.Syls) > 0 {
				out = append(out, ent.Syls[0])
				i++
				continue
			}
			return "", fmt.Errorf("未能自动识别「%c」的读音，请手动填写拼音", r)
		}
		if syls, ok := asciiRunePinyin(r); ok {
			out = append(out, syls...)
			i++
			continue
		}
		return "", fmt.Errorf("字符「%c」无法自动推导拼音，请手动填写拼音", r)
	}
	if len(out) == 0 {
		return "", errors.New("未能推导拼音，请手动填写")
	}
	if len(out) > 32 {
		return "", errors.New("词条音节数超过上限（最多 32 个音节）")
	}
	return strings.Join(out, " "), nil
}

// ResolveCustomPinyin 规范化用户输入的拼音（支持空格分隔、撇号分隔、带调号/调号数字、ü/u:/v、无空格连写切分），
// 或在 rawPinyin 为空时依据词典最长词匹配自动推导读音（支持多音字合成词如「重庆火锅」与中英混排词如「T恤」「哆啦A梦」）。
func ResolveCustomPinyin(word, rawPinyin string, d *Dict) (string, error) {
	word = strings.TrimSpace(word)
	if word == "" {
		return "", errors.New("请输入词条内容")
	}
	if !utf8.ValidString(word) || strings.ContainsAny(word, "\x00\t\r\n") {
		return "", errors.New("词条包含非法控制字符")
	}

	rawPinyin = strings.TrimSpace(rawPinyin)
	if rawPinyin == "" {
		return deriveWordPinyin(word, d)
	}

	cleaned := stripAccentsAndSeparators(rawPinyin)
	tokens := strings.Fields(cleaned)
	if len(tokens) == 0 {
		return deriveWordPinyin(word, d)
	}

	if len(tokens) == 1 {
		syls, err := segmentUnspacedPinyin(tokens[0], word, d)
		if err != nil {
			return "", err
		}
		return strings.Join(syls, " "), nil
	}

	var syls []string
	for _, tok := range tokens {
		if cs, ok := canonicalizeSingleSyllable(tok); ok {
			syls = append(syls, cs)
			continue
		}
		sub, err := segmentUnspacedPinyin(tok, "", d)
		if err != nil {
			return "", fmt.Errorf("无效拼音音节 %q", tok)
		}
		syls = append(syls, sub...)
	}
	if len(syls) == 0 || len(syls) > 32 {
		return "", errors.New("拼音音节数量必须在 1 到 32 之间")
	}
	return strings.Join(syls, " "), nil
}

// ValidateCustomDictEntry 校验并规范化单条自定义词典词条。
func ValidateCustomDictEntry(entry CustomDictEntry, d *Dict) (CustomDictEntry, error) {
	word := strings.TrimSpace(entry.Word)
	if word == "" {
		return CustomDictEntry{}, errors.New("请输入词条内容")
	}
	if !utf8.ValidString(word) || strings.ContainsAny(word, "\x00\t\r\n") {
		return CustomDictEntry{}, errors.New("词条包含非法控制字符")
	}
	if utf8.RuneCountInString(word) > 64 {
		return CustomDictEntry{}, errors.New("词条长度不能超过 64 个字符")
	}
	py, err := ResolveCustomPinyin(word, entry.Pinyin, d)
	if err != nil {
		return CustomDictEntry{}, err
	}
	weight := entry.Weight
	if weight < 0 {
		weight = DefaultCustomWordWeight
	}
	if weight > 1_000_000_000 {
		weight = 1_000_000_000
	}
	return CustomDictEntry{
		Word:   word,
		Pinyin: py,
		Weight: weight,
	}, nil
}

// ParseCustomDictEntries 解析 Rime 兼容的 .dict.yaml 字节流为 CustomDictEntry 切片。
func ParseCustomDictEntries(data []byte) ([]CustomDictEntry, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	lines := strings.Split(string(data), "\n")
	inHeader := false
	var entries []CustomDictEntry
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if line == "---" {
			inHeader = true
			continue
		}
		if line == "..." {
			inHeader = false
			continue
		}
		if inHeader {
			if strings.HasPrefix(line, "#") || !strings.Contains(rawLine, "\t") {
				continue
			}
		} else if strings.HasPrefix(line, "#") && !strings.Contains(rawLine, "\t") {
			continue
		}
		word, pyStr, weightStr, hasWeight, ok := splitCustomDictTSVRow(rawLine)
		if !ok {
			continue
		}
		syls := strings.Fields(pyStr)
		if len(syls) == 0 || len(syls) > 32 {
			continue
		}
		valid := true
		for i, sy := range syls {
			cs, ok := canonicalizeSingleSyllable(sy)
			if !ok {
				valid = false
				break
			}
			syls[i] = cs
		}
		if !valid {
			continue
		}
		weight := 0
		if hasWeight {
			weight = parseYAMLWeight(weightStr)
		}
		entries = append(entries, CustomDictEntry{
			Word:   word,
			Pinyin: strings.Join(syls, " "),
			Weight: weight,
		})
	}
	return entries, nil
}

// LoadCustomDictEntries 从文件读取自定义词典词条；若文件不存在（os.ErrNotExist）返回 (nil, nil)。
func LoadCustomDictEntries(path string) ([]CustomDictEntry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseCustomDictEntries(data)
}

// FormatCustomDictYAML 将词条格式化为标准 Rime 兼容的 .dict.yaml 文本。
func FormatCustomDictYAML(entries []CustomDictEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("# Sora 自定义用户词典（Rime 兼容格式：词条<TAB>拼音<TAB>权重）\n")
	buf.WriteString("---\n")
	buf.WriteString("name: custom\n")
	buf.WriteString("version: \"1.0\"\n")
	buf.WriteString("sort: by_weight\n")
	buf.WriteString("...\n")
	for _, e := range entries {
		if e.Weight > 0 {
			fmt.Fprintf(&buf, "%s\t%s\t%d\n", e.Word, e.Pinyin, e.Weight)
		} else {
			fmt.Fprintf(&buf, "%s\t%s\n", e.Word, e.Pinyin)
		}
	}
	return buf.Bytes()
}

// SaveCustomDictEntries 校验并以原子方式（temp + fsync + close + rename）将词条写入 path。
func SaveCustomDictEntries(path string, entries []CustomDictEntry) error {
	normalized := make([]CustomDictEntry, 0, len(entries))
	for _, e := range entries {
		ve, err := ValidateCustomDictEntry(e, nil)
		if err != nil {
			return err
		}
		normalized = append(normalized, ve)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".custom-dict-*.tmp")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)

	payload := FormatCustomDictYAML(normalized)
	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func customEntryInitials(pinyin string) string {
	fields := strings.Fields(pinyin)
	var b strings.Builder
	b.Grow(len(fields))
	for _, f := range fields {
		if len(f) > 0 {
			b.WriteByte(f[0])
		}
	}
	return b.String()
}

// FilterCustomDictEntries 按词面、空格拼音、连写拼音或声母首字母筛选词条，返回匹配的原始下标列表。
func FilterCustomDictEntries(entries []CustomDictEntry, query string) []int {
	q := strings.TrimSpace(query)
	if q == "" {
		out := make([]int, len(entries))
		for i := range entries {
			out[i] = i
		}
		return out
	}
	qLower := strings.ToLower(q)
	qCompact := strings.Join(strings.Fields(stripAccentsAndSeparators(qLower)), "")

	var out []int
	for i, e := range entries {
		if strings.Contains(strings.ToLower(e.Word), qLower) ||
			strings.Contains(e.Pinyin, qLower) {
			out = append(out, i)
			continue
		}
		if qCompact != "" {
			compactPy := strings.ReplaceAll(e.Pinyin, " ", "")
			if strings.Contains(compactPy, qCompact) ||
				strings.Contains(customEntryInitials(e.Pinyin), qCompact) {
				out = append(out, i)
			}
		}
	}
	return out
}

func defaultUserDictFilePath() string {
	if override := strings.TrimSpace(os.Getenv("IMECORE_USER_DICT")); override != "" {
		return override
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "imecore", "user.dict")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "imecore", "user.dict")
	}
	return ""
}

// InspectUserDictSummary 无锁只读统计 user.dict 中的学习词条总数与置顶词条数（忽略末尾未写完的半行 delta，
// 不与运行中 IBus/Fcitx5 守护进程的独占 flock 产生任何锁竞争）。
func InspectUserDictSummary(path string) (total int, pinned int, exists bool) {
	if path == "" {
		path = defaultUserDictFilePath()
	}
	if path == "" {
		return 0, 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()

	words := make(map[string]diskWord)
	reader := bufio.NewReader(f)
	v2 := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			break
		}
		if err == io.EOF {
			if len(line) == 0 {
				break
			}
			if v2 && (strings.HasPrefix(line, deltaPrefix) || strings.HasPrefix(deltaPrefix, line)) {
				break
			}
		}
		line = strings.TrimRight(line, "\r\n")
		if line == userHeader {
			v2 = true
			continue
		}
		if v2 && strings.HasPrefix(line, deltaPrefix+"[") {
			var batch []diskWord
			if json.Unmarshal([]byte(line[len(deltaPrefix):]), &batch) == nil {
				for _, r := range batch {
					key := r.Word + "\x00" + r.Pinyin
					if r.Count == 0 && !r.Pinned {
						delete(words, key)
					} else {
						words[key] = r
					}
				}
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.SplitN(line, "\t", 4)
		if len(cols) < 3 {
			continue
		}
		count, convErr := strconv.Atoi(cols[2])
		if convErr != nil || count < 0 || (count == 0 && !v2) {
			continue
		}
		var m diskWord
		if v2 && len(cols) == 4 {
			_ = json.Unmarshal([]byte(cols[3]), &m)
		}
		m.Word, m.Pinyin, m.Count = cols[0], cols[1], count
		if m.Count > 0 || m.Pinned {
			words[m.Word+"\x00"+m.Pinyin] = m
		}
	}
	for _, m := range words {
		total++
		if m.Pinned {
			pinned++
		}
	}
	return total, pinned, true
}
