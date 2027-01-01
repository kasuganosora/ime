package imecore

// engine.go — 线程安全的核心转换引擎（Viterbi 整句解码 + 系统词库 + 负 PMI Bigram + 自学习）。

import (
	"cmp"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"
)

type resourceCloser interface {
	Close() error
}

type staticVocabChecker interface {
	HasStaticVocab() bool
}

type rightNeighborIter interface {
	ForEachRight(prevID int, fn func(curID int, cost float64) bool)
}

func closeBigramResource(b *Bigram) error {
	if b == nil {
		return nil
	}
	if c, ok := any(b).(resourceCloser); ok {
		return c.Close()
	}
	return nil
}

func closeDictResource(d *Dict) error {
	if d == nil {
		return nil
	}
	oldBg := d.bigram
	var dictErr error
	if c, ok := any(d).(resourceCloser); ok {
		dictErr = c.Close()
	}
	return errors.Join(dictErr, closeBigramResource(oldBg))
}

func closeAssocResource(a *AssocTable) error {
	if a == nil {
		return nil
	}
	if c, ok := any(a).(resourceCloser); ok {
		return c.Close()
	}
	return nil
}

func closeMLPResource(m *RerankMLP) error {
	if m == nil {
		return nil
	}
	if c, ok := any(m).(resourceCloser); ok {
		return c.Close()
	}
	return nil
}

func closeRadicalResource(r *RadicalDict) error {
	if r == nil {
		return nil
	}
	return r.Close()
}

func readTotalHeapAllocs() uint64 {
	samples := [1]metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(samples[:])
	if samples[0].Value.Kind() == metrics.KindUint64 {
		return samples[0].Value.Uint64()
	}
	return 0
}

// cloneCandidatesToHeap 将最终返回的候选（<= maxOut）打包复制到单块 Go 堆字符串，
// 确保候选既不引用池化临时缓冲，也不在 Engine.Close()/Munmap 后指向已卸载的 mmap 页。
func cloneCandidatesToHeap(out []Candidate) []Candidate {
	if len(out) == 0 {
		return out
	}
	total := 0
	for i := range out {
		total += len(out[i].Word) + len(out[i].Pinyin) + len(out[i].ReadingAnnotation) + len(out[i].vmodeStrokes)
	}
	if total == 0 {
		return out
	}
	buf := make([]byte, 0, total)
	for i := range out {
		buf = append(buf, out[i].Word...)
		buf = append(buf, out[i].Pinyin...)
		buf = append(buf, out[i].ReadingAnnotation...)
		buf = append(buf, out[i].vmodeStrokes...)
	}
	slab := unsafe.String(unsafe.SliceData(buf), len(buf))
	off := 0
	for i := range out {
		if n := len(out[i].Word); n > 0 {
			out[i].Word = slab[off : off+n]
			off += n
		}
		if n := len(out[i].Pinyin); n > 0 {
			out[i].Pinyin = slab[off : off+n]
			off += n
		}
		if n := len(out[i].ReadingAnnotation); n > 0 {
			out[i].ReadingAnnotation = slab[off : off+n]
			off += n
		}
		if n := len(out[i].vmodeStrokes); n > 0 {
			out[i].vmodeStrokes = slab[off : off+n]
			off += n
		}
	}
	return out
}

var Version = "1.5.1"

// Config 控制引擎运行参数。
type Config struct {
	DisableAbbreviations   bool
	DisablePersonalization bool
	DisableVMode           bool // 是否禁用 v 前缀部件拆字与笔画查字模式（默认 false，即默认开启）
	EnableFuzzy            bool // 是否开启方言模糊音（z/zh、c/ch、s/sh、n/l、l/r、h/f、in/ing、en/eng、an/ang，默认 true）
	EnableTypoCorrection   bool // 是否开启键盘错键纠错与固定音素拼写规则（gn/mg→ng、uen→un、iou→iu、uei→ui，默认 true，独立于模糊音）
	PreferCorrection       bool // 是否允许有证据的整句纠错胜过有效的原样首选（默认 false）
	EnableRerank           bool // 已加载 MLP 模型时是否启用层内重排（默认 true）
	EnableAssoc            bool // 上屏后是否给出下一词联想（默认 true）
	MaxCandidates          int  // 单次转换最多返回候选数（默认 20）
	PageSize               int  // 会话默认每页候选数（默认 9）
}

// DefaultConfig 返回推荐默认配置。
func DefaultConfig() Config {
	return Config{
		EnableFuzzy:          true,
		EnableTypoCorrection: true,
		EnableRerank:         true,
		EnableAssoc:          true,
		MaxCandidates:        20,
		PageSize:             9,
	}
}

func sanitizeConfig(c Config) Config {
	if c.MaxCandidates <= 0 {
		c.MaxCandidates = 20
	}
	if c.MaxCandidates > 100 {
		c.MaxCandidates = 100
	}
	if c.PageSize <= 0 {
		c.PageSize = DefaultConfig().PageSize
	}
	if c.PageSize > 20 {
		c.PageSize = 20
	}
	return c
}

// EngineStats 返回引擎当前词库加载统计。
type EngineStats struct {
	DictEntries   int
	BigramEntries int
	UserWords     int
	MaxSyl        int
	HasSysDict    bool
	HasMLP        bool
	HasRadical    bool
}

// Candidate 表示一条整句或前缀候选。
type Candidate struct {
	Word              string  // 候选纯净汉字词/句（上屏与自学习一律使用该纯净文本）
	Pinyin            string  // 对应规范化无调拼音（空格分隔，供自学习与词库对齐）
	ReadingAnnotation string  // v 模式带声调注音（如 "yàn"、"āo"；普通拼音候选为空串）
	Score             float64 // 综合得分，越大越靠前
	Src               int     // SourceSys / SourcePhrase / SourceUser / SourceRaw
	ConsumedChars     int     // 该候选消耗规范化原始按键串的前缀字节数（供部分选词上屏）
	Full              bool    // 是否覆盖全部已输入按键
	Aligned           bool    // 是否音节完全对齐（非前缀补全/延伸预测）

	// 以下字段只在 core 内部用于统一排序和反馈，不改变 C ABI。
	// rankScore 是 MLP 改写 Score 之前的 Viterbi 路径分；纠正路径会把它减去
	// 原串长度差的奖励和编辑代价，换成可与原样路径比较的分数。
	rankScore         float64
	rawCost           int
	fromAbbrev        bool
	abbrevFrags       uint8
	correction        bool
	correctionKind    correctionKind
	correctionPenalty float64
	vmodeKind         vmodeKind
	vmodeStrokes      string
}

// IsCorrected 报告该候选是否由键盘错键纠错路径生成。
func (c Candidate) IsCorrected() bool {
	return c.correction
}

// IsVMode 报告该候选是否由 v 模式拆字/笔画查字引擎生成。
func (c Candidate) IsVMode() bool {
	return c.vmodeKind != vmodeNone || c.ReadingAnnotation != ""
}

// DisplayWord 返回面向候选栏渲染的显示文本（v 模式返回 "焱 (yàn)"，普通模式返回纯净 Word）。
func (c Candidate) DisplayWord() string {
	if c.ReadingAnnotation != "" {
		return c.Word + " (" + c.ReadingAnnotation + ")"
	}
	return c.Word
}

// AuxHint 返回当前候选被高亮时的辅助提示栏文本（v 模式拆字/笔画提示或错键纠错提示）。
func (c Candidate) AuxHint() string {
	if c.vmodeKind == vmodeStroke {
		glyphs := formatStrokeGlyphs(c.vmodeStrokes)
		if glyphs != "" && c.ReadingAnnotation != "" {
			return "笔画: " + glyphs + " · " + c.ReadingAnnotation
		}
		if glyphs != "" {
			return "笔画: " + glyphs
		}
	}
	if c.IsVMode() {
		return "拆字: " + c.DisplayWord()
	}
	if c.correction && c.Pinyin != "" {
		return "纠错: " + c.Pinyin
	}
	return ""
}

// Engine 封装只读词典、bigram 与用户自学习词库，支持多会话并发安全访问。
type Engine struct {
	mu      sync.RWMutex
	cfg     Config
	dataDir string
	dict    *Dict
	user    *UserDict
	mlp     *RerankMLP
	assoc   *AssocTable
	imar    assocRankState
	radical *RadicalDict
}

// NewEngine 创建新的输入法核心引擎实例。
func NewEngine(cfg Config) *Engine {
	return &Engine{
		cfg:  sanitizeConfig(cfg),
		dict: NewDict(),
		user: NewUserDict(),
	}
}

// Close 停止用户词库后台持久化协程并释放所有底层 mmap 词典/模型资源。可重复安全调用。
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	u := e.user
	e.mu.RUnlock()
	var userErr error
	if u != nil {
		userErr = u.Close()
	}

	e.mu.Lock()
	oldDict := e.dict
	oldAssoc := e.assoc
	oldMLP := e.mlp
	oldRadical := e.radical
	e.dataDir = ""
	e.dict = NewDict()
	e.assoc = nil
	e.imar.reset(nil, assocAux{}, "")
	e.mlp = nil
	e.radical = nil
	e.mu.Unlock()

	return errors.Join(
		userErr,
		closeDictResource(oldDict),
		closeAssocResource(oldAssoc),
		closeMLPResource(oldMLP),
		closeRadicalResource(oldRadical),
	)
}

func (e *Engine) Config() Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg
}

func (e *Engine) SetConfig(cfg Config) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = sanitizeConfig(cfg)
}

func (e *Engine) Stats() EngineStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	bi := 0
	if e.dict.bigram != nil {
		bi = e.dict.bigram.EntryCount
	}
	return EngineStats{
		DictEntries:   e.dict.Len(),
		BigramEntries: bi,
		UserWords:     e.user.Len(),
		MaxSyl:        e.dict.MaxSyl(),
		HasSysDict:    e.dict.hasSys,
		HasMLP:        e.mlp != nil,
		HasRadical:    e.radical != nil,
	}
}

// HasRadicalDict 报告引擎是否已加载 IMCR v1 拆字与笔画词典。
func (e *Engine) HasRadicalDict() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	ok := e.radical != nil
	e.mu.RUnlock()
	return ok
}

// LoadRadicalDict 加载 IMCR v1 拆字与笔画词典（如 dicts/imecore_radical.bin）。
func (e *Engine) LoadRadicalDict(path string) (int, error) {
	rd, err := LoadRadicalDict(path)
	if err != nil {
		return 0, err
	}
	e.mu.Lock()
	old := e.radical
	e.radical = rd
	e.mu.Unlock()
	if old != nil && old != rd {
		_ = closeRadicalResource(old)
	}
	return rd.CharCount(), nil
}

// Dict 返回内部词典指针（仅供低层测试/检查，写入请通过 Engine 方法）。
func (e *Engine) Dict() *Dict {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dict
}

// UserDict 返回用户自学习词库指针。
func (e *Engine) UserDict() *UserDict {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.user
}

// LoadBigram 加载 imecore_bigram.bin，并按需回填已加载词典中的 BigramID。
func (e *Engine) LoadBigram(path string) error {
	bg, err := LoadBigram(path)
	if err != nil {
		return err
	}
	hasStaticVocab := false
	if sv, ok := any(bg).(staticVocabChecker); ok && sv.HasStaticVocab() {
		hasStaticVocab = true
	}
	e.mu.Lock()
	oldBg := e.dict.bigram
	if !hasStaticVocab {
		e.dict.backfillBigram(bg)
	}
	e.dict.SetBigram(bg)
	e.mu.Unlock()
	if oldBg != nil && oldBg != bg {
		_ = closeBigramResource(oldBg)
	}
	return nil
}

// LoadNativeDict 加载 IMCD 词典，例如 dicts/imecore_dict.bin。
func (e *Engine) LoadNativeDict(path string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return LoadNativeDict(path, e.dict, e.dict.bigram)
}

// LoadCustomDictYAML 叠加 Rime 兼容的 .dict.yaml 词表并完成索引刷新。
func (e *Engine) LoadCustomDictYAML(path string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return LoadCustomDictYAML(path, e.dict)
}

// LoadDataDir 从原生开源数据目录（如 dicts/）依次加载词典、可选 custom.dict.yaml 热叠加、bigram、重排模型、联想表与拆字/笔画词典。
func (e *Engine) LoadDataDir(dir string) (int, error) {
	alloc0 := readTotalHeapAllocs()

	// 若在已加载过的 Engine 上重新调用 LoadDataDir，先卸载旧映射再并行映射新词典/模型，避免重复占用 VMA。
	e.mu.Lock()
	wasLoaded := e.dict.Len() > 0 || e.dict.bigram != nil || e.assoc != nil || e.mlp != nil || e.radical != nil
	e.imar.reset(nil, assocAux{}, "")
	var prevDict *Dict
	var prevAssoc *AssocTable
	var prevMLP *RerankMLP
	var prevRadical *RadicalDict
	if wasLoaded {
		prevDict = e.dict
		prevAssoc = e.assoc
		prevMLP = e.mlp
		prevRadical = e.radical
		e.dataDir = ""
		e.dict = NewDict()
		e.assoc = nil
		e.mlp = nil
		e.radical = nil
	}
	e.mu.Unlock()
	if wasLoaded {
		_ = closeDictResource(prevDict)
		_ = closeAssocResource(prevAssoc)
		_ = closeMLPResource(prevMLP)
		_ = closeRadicalResource(prevRadical)
	}

	sep := string(os.PathSeparator)
	biPath := dir + sep + "imecore_bigram.bin"
	dictPath := dir + sep + "imecore_dict.bin"
	mlpPath := dir + sep + "imecore_rerank.bin"
	assocPath := dir + sep + "imecore_assoc.bin"
	radPath := dir + sep + "imecore_radical.bin"
	dirCustom := dir + sep + "custom.dict.yaml"
	userCustom, _ := CustomDictPath()

	// 独立文件并行加载。可选 IMAR 读取失败时仍可使用原联想排序。
	var (
		wg       sync.WaitGroup
		bg       *Bigram
		bgErr    error
		mlp      *RerankMLP
		mlpErr   error
		assoc    *AssocTable
		assocErr error
		imar     *AssocRanker
		imarAux  assocAux
		imarDiag string
		rad      *RadicalDict
		radErr   error
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		imar, imarAux, imarDiag = loadOptionalAssocRanker(dir+sep+"imecore_assoc_rank.bin", dir+sep+"imecore_assoc_aux.bin")
	}()
	go func() {
		defer wg.Done()
		b, err := LoadBigram(biPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			bgErr = err
			return
		}
		bg = b
	}()
	go func() {
		defer wg.Done()
		m, err := LoadMLP(mlpPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			mlpErr = err
			return
		}
		mlp = m
	}()
	go func() {
		defer wg.Done()
		a, err := LoadAssocTable(assocPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			assocErr = err
			return
		}
		assoc = a
	}()
	go func() {
		defer wg.Done()
		r, err := LoadRadicalDict(radPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			radErr = err
			return
		}
		rad = r
	}()

	var overlayPayloads [][]byte
	if data, err := os.ReadFile(dirCustom); err == nil {
		overlayPayloads = append(overlayPayloads, data)
	}
	if userCustom != "" && filepath.Clean(userCustom) != filepath.Clean(dirCustom) {
		if data, rErr := os.ReadFile(userCustom); rErr == nil {
			overlayPayloads = append(overlayPayloads, data)
		}
	}

	newDict := NewDict()
	n, dictErr := loadNativeDictOpts(dictPath, newDict, nil, len(overlayPayloads) == 0)
	if dictErr == nil && len(overlayPayloads) > 0 {
		for _, ovData := range overlayPayloads {
			if added, ovErr := parseCustomDictYAMLOpts(ovData, newDict, false); ovErr == nil {
				n += added
			}
		}
		newDict.Finalize()
	}

	wg.Wait()

	var firstErr error
	for _, err := range []error{bgErr, dictErr, mlpErr, assocErr, radErr} {
		if err != nil {
			firstErr = err
			break
		}
	}
	if firstErr != nil {
		_ = closeDictResource(newDict)
		_ = closeBigramResource(bg)
		_ = closeMLPResource(mlp)
		_ = closeAssocResource(assoc)
		_ = closeRadicalResource(rad)
		if bgErr != nil || dictErr != nil {
			return 0, firstErr
		}
		return n, firstErr
	}

	if bg != nil {
		hasStaticVocab := false
		if sv, ok := any(bg).(staticVocabChecker); ok && sv.HasStaticVocab() {
			hasStaticVocab = true
		}
		if !hasStaticVocab {
			newDict.backfillBigram(bg)
		}
		newDict.SetBigram(bg)
	}

	e.mu.Lock()
	raceDict := e.dict
	raceAssoc := e.assoc
	raceMLP := e.mlp
	raceRadical := e.radical
	e.dict = newDict
	e.assoc = assoc
	e.imar.reset(imar, imarAux, imarDiag)
	e.mlp = mlp
	e.radical = rad
	e.dataDir = dir
	e.mu.Unlock()

	_ = closeDictResource(raceDict)
	_ = closeAssocResource(raceAssoc)
	_ = closeMLPResource(raceMLP)
	_ = closeRadicalResource(raceRadical)

	// 仅在加载过程产生了超过 8 MiB 的瞬态堆分配（如 IMCD v1 回退或大体积 custom.dict.yaml）时主动回收 OS 页，
	// 保持零拷贝 IMCD v2 mmap 路径 < 1ms 启动。
	if alloc1 := readTotalHeapAllocs(); alloc1 > alloc0 && alloc1-alloc0 > 8<<20 {
		runtime.GC()
		debug.FreeOSMemory()
	}
	return n, nil
}

// ReloadCustomDict 在不卸载/重映射 imecore_dict.bin 的前提下（< 1ms），重新读取可选的
// <dataDir>/custom.dict.yaml 与 ${XDG_CONFIG_HOME:-~/.config}/imecore/custom.dict.yaml，
// 并原子刷新动态词典覆盖层。若自定义词典文件已被删除（os.ErrNotExist），则清空旧覆盖词条并返回 (0, nil)。
func (e *Engine) ReloadCustomDict() (int, error) {
	if e == nil {
		return 0, errors.New("nil engine")
	}
	e.mu.RLock()
	dataDir := e.dataDir
	e.mu.RUnlock()

	var paths []string
	if dataDir != "" {
		paths = append(paths, filepath.Join(dataDir, "custom.dict.yaml"))
	}
	if userCustom, err := CustomDictPath(); err == nil && userCustom != "" {
		if len(paths) == 0 || filepath.Clean(paths[0]) != filepath.Clean(userCustom) {
			paths = append(paths, userCustom)
		}
	}

	var payloads [][]byte
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		payloads = append(payloads, data)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.dict.ResetOverlay()
	loaded := 0
	for _, data := range payloads {
		n, err := parseCustomDictYAMLOpts(data, e.dict, false)
		if err != nil {
			return loaded, err
		}
		loaded += n
	}
	e.dict.Finalize()
	return loaded, nil
}

// LoadUserDict 从文件加载持久化用户自学习词库。
func (e *Engine) LoadUserDict(path string) (int, error) {
	e.mu.RLock()
	u := e.user
	e.mu.RUnlock()
	return u.LoadFile(path)
}

// SaveUserDict 将用户自学习词库原子落盘。
func (e *Engine) SaveUserDict(path string) error {
	e.mu.RLock()
	u := e.user
	e.mu.RUnlock()
	return u.SaveFile(path)
}

// LoadMLP 加载 IMCM 重排模型（失败时清空已有模型并优雅降级）。
func (e *Engine) LoadMLP(path string) error {
	m, err := LoadMLP(path)
	e.mu.Lock()
	oldMLP := e.mlp
	if err != nil {
		e.mlp = nil
		e.mu.Unlock()
		if oldMLP != nil {
			_ = closeMLPResource(oldMLP)
		}
		return err
	}
	e.mlp = m
	e.mu.Unlock()
	if oldMLP != nil && oldMLP != m {
		_ = closeMLPResource(oldMLP)
	}
	return nil
}

// UnloadMLP 卸载当前 MLP 模型（之后转换自动退回基线 Viterbi 排序）。
func (e *Engine) UnloadMLP() {
	e.mu.Lock()
	oldMLP := e.mlp
	e.mlp = nil
	e.mu.Unlock()
	if oldMLP != nil {
		_ = closeMLPResource(oldMLP)
	}
}

// SetRerankEnabled 切换 MLP 重排开关（不卸载已加载的模型权重）。
func (e *Engine) SetRerankEnabled(enabled bool) {
	e.mu.Lock()
	e.cfg.EnableRerank = enabled
	e.mu.Unlock()
}

// SetVModeEnabled 切换 v 模式拆字/笔画查字开关（不卸载已加载的拆字词典）。
func (e *Engine) SetVModeEnabled(enabled bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.cfg.DisableVMode = !enabled
	e.mu.Unlock()
}

// AddWord 手动向词典添加词条（适用于种子词/测试/热词注入）。
func (e *Engine) AddWord(word string, syls []string, score float64, src int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dict.Add(word, syls, score, src)
	e.dict.Finalize()
}

// Learn 记录一次用户上屏词条。
func (e *Engine) Learn(word string, syls []string) {
	e.mu.RLock()
	u := e.user
	e.mu.RUnlock()
	u.Learn(word, syls)
}

// LearnPinyin 以空格分隔拼音字符串学习用户词条。
func (e *Engine) LearnPinyin(word, pinyin string) {
	syls := strings.Fields(normalizeKeys(pinyin))
	if len(syls) == 0 {
		return
	}
	e.Learn(word, syls)
}

// Convert 执行无上下文的整句转换。
func (e *Engine) Convert(keys string) []Candidate {
	return e.ConvertWithContext(keys, "")
}

// ConvertWithContext 执行带前词 bigram 语境的整句转换（例如部分选词后的剩余拼音）。
// prevWord 可以是已切好的前词，也可以是外层送入的光标前文；core 会自行切出最后一词。
func (e *Engine) ConvertWithContext(keys, prevWord string) []Candidate {
	e.mu.RLock()
	defer e.mu.RUnlock()
	maxOut := e.cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}
	if e.radical != nil && isVModeTrigger(keys, e.cfg) {
		if vcands := e.radical.Query(keys, maxOut); len(vcands) > 0 {
			return vcands
		}
	}
	user := e.user
	if e.cfg.DisablePersonalization {
		user = nil
	}
	prev1, contextLen := resolveConvertContext(e.dict, prevWord)
	if prev1 == "" {
		out := convertInternal(keys, "", 0, e.dict, user, e.mlp, e.cfg)
		return e.user.personalize(keys, "", out, e.cfg)
	}
	// 单音节近音/错键词在上下文重排时需要更多候选才能找到真正的搭配；
	// 仅对单音节输入把内部池扩到受控的 100 条，多音节仍用用户原上限。
	// 最终结果一律截回 MaxCandidates，不再把未截断的上百条候选暴露出去。
	poolCfg := e.cfg
	normKeys := normalizeKeys(keys)
	if isSingleSyllableInput(normKeys, e.cfg) {
		poolCfg.MaxCandidates = 100
	}
	base := convertInternal(keys, "", 0, e.dict, user, e.mlp, poolCfg)
	ctx := convertInternal(keys, prev1, contextLen, e.dict, user, e.mlp, poolCfg)
	out := stabilizeContextCandidatesWithConfig(base, ctx, normKeys, prev1, e.dict, e.cfg)
	if len(out) > maxOut {
		out = out[:maxOut]
	}
	finalizePresentationScores(out)
	return e.user.personalize(keys, prev1, out, e.cfg)
}

// Associate 根据前词返回系统词典与用户选词记录中的下一词候选。
func (e *Engine) Associate(prevWord string) []Candidate {
	return e.AssociateWithContext("", prevWord)
}

// AssociateWithContext 使用前两词做 trigram 联想；prev2 为空时退回 bigram/短语联想。
func (e *Engine) AssociateWithContext(prev2, prevWord string) []Candidate {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.associateWithContextLocked(prev2, prevWord, nil)
}

type assocScored struct {
	word  string
	syls  []string
	src   int
	score float64
	cost  float64
}

type assocScratch struct {
	bi           assocBiCache
	ranked       []assocScored
	index        map[string]int
	personalized bool
}

var assocScratchPool = sync.Pool{
	New: func() any {
		return &assocScratch{
			ranked: make([]assocScored, 0, 128),
			index:  make(map[string]int, 128),
		}
	},
}

func acquireAssocScratch() *assocScratch {
	return assocScratchPool.Get().(*assocScratch)
}

func releaseAssocScratch(sc *assocScratch) {
	sc.bi.reset()
	sc.personalized = false
	if cap(sc.ranked) > 4096 {
		sc.ranked = make([]assocScored, 0, 128)
	} else {
		clear(sc.ranked)
		sc.ranked = sc.ranked[:0]
	}
	if len(sc.index) > 4096 {
		sc.index = make(map[string]int, 128)
	} else {
		clear(sc.index)
	}
	assocScratchPool.Put(sc)
}

func (e *Engine) associateWithContextLocked(prev2, prevWord string, samples *[]AssocSample) []Candidate {
	if e == nil || !e.cfg.EnableAssoc || prevWord == "" || e.dict == nil {
		return nil
	}
	user := e.user
	if e.cfg.DisablePersonalization || samples != nil {
		user = nil
	}
	var trace *assocTrace
	if samples != nil {
		trace = &assocTrace{paths: make(map[string][]AssocSource)}
	}
	bg := e.dict.bigram
	limit := e.cfg.MaxCandidates
	if limit <= 0 {
		limit = 20
	}
	tryWords := assocLookupKeys(prevWord)

	lookupMeta := func(w string) (rawCost float64, src int, syls []string, ok bool) {
		rc, s, found := e.dict.LookupWordMeta(w)
		return float64(rc), s, nil, found
	}
	var joinStack [96]byte
	hasJoinedWord := func(a, b string) bool {
		if len(a)+len(b) <= len(joinStack) {
			n := copy(joinStack[:], a)
			n += copy(joinStack[n:], b)
			_, _, ok := e.dict.LookupWordMeta(unsafe.String(&joinStack[0], n))
			return ok
		}
		_, _, ok := e.dict.LookupWordMeta(a + b)
		return ok
	}

	sc := acquireAssocScratch()
	defer releaseAssocScratch(sc)
	ranked := sc.ranked[:0]
	index := sc.index
	var repeats assocRepeatGuard
	if e.assoc != nil && e.assoc.avoidRepeats {
		repeats = repeatGuard(prevWord)
	}

	addMeta := func(word string, syls []string, src int, score float64) {
		if word == "" || repeats.blocks(word) {
			return
		}
		// Only boost attested continuations. A few previous selections can
		// break close ties, but cannot bridge the table/fallback score gap.
		if count := user.effectiveCount(word); count > 0 {
			score += 100 * float64(min(count, 4))
			sc.personalized = true
		}
		if trace != nil {
			trace.record(word, score)
		}
		if i, ok := index[word]; ok {
			if score > ranked[i].score {
				ranked[i].score = score
				if syls != nil {
					ranked[i].syls = syls
				}
				ranked[i].src = src
				ranked[i].cost = -score
			}
			return
		}
		index[word] = len(ranked)
		ranked = append(ranked, assocScored{
			word:  word,
			syls:  syls,
			src:   src,
			score: score,
			cost:  -score,
		})
	}
	add := func(word string, ent Entry, score float64) {
		addMeta(word, ent.Syls, ent.Src, score)
	}
	scoreNext := func(prev, word string, base float64, triScore, biScore uint16, phraseHit bool) float64 {
		// Rank by open next-word frequency. Phrase cost only orders candidates
		// that the sentence table has not already scored.
		convBoost := assocConversationalBoost(prev, word)
		table := float64(biScore) + 1.35*float64(triScore)
		if table > 0 {
			score := 4000 + table + convBoost
			if phraseHit {
				score += 8
			}
			return score
		}
		score := base
		if score > 1800 {
			score = 1800
		}
		if convBoost > 0 {
			// Conversational particles/continuations on 1-char function words
			// (e.g. 在哪里/是不是/了吗/的时候) should surface in top-8 even if
			// absent from news-biased IMCA bigrams.
			score = max(score, 3900) + convBoost
		} else if phraseHit && assocRuneLen(word) == 1 {
			score += 4
		}
		return score
	}
	for _, suf := range e.dict.PhraseSuffixes(tryWords[0], 80) {
		if suf.RawCost > assocPhraseCostLimit(tryWords[0], suf.Word) {
			continue
		}
		word, ent, ok := e.dict.normalizeAssocSuffix(tryWords[0], suf.Word)
		if !ok {
			continue
		}
		var biScore, triScore uint16
		if e.assoc != nil {
			biScore = sc.bi.score(e.assoc, tryWords[0], word)
			triScore = e.assoc.TrigramScore(prev2, tryWords[0], word)
			// Long tails such as 先做测试 come from decode-eval sentences, not next-word usage.
			if assocRuneLen(word) >= 4 && biScore == 0 && triScore == 0 {
				continue
			}
		}
		trace.from("phrase", tryWords[0], suf.Word)
		add(word, ent, scoreNext(tryWords[0], word, assocPhraseScore(suf.RawCost, ent.RawCost, assocRuneLen(word)), triScore, biScore, true))
	}
	// Before sorting, the first entries in index are exactly the accepted
	// phrase suffixes, even if a later source wins the max-score merge.
	phraseCount := len(ranked)
	if prev2 == "" {
		if convMap, ok := assocConversationalBoostMap[tryWords[0]]; ok {
			for next, boost := range convMap {
				if rc, src, syls, exists := lookupMeta(next); exists && e.dict.assocNextOK(tryWords[0], next, Entry{Word: next, RawCost: rc, Src: src}) {
					trace.from("conversation", tryWords[0], next)
					addMeta(next, syls, src, 68000+boost)
				}
			}
		}
	}
	exactPhraseCount := len(ranked)
	exactCovered := false
	if e.assoc != nil {
		prev2Keys := assocLookupKeys(prev2)
		addAssocItem := func(key, word string, triScore, biScore uint16, base float64, suffixDiscount bool) {
			if word == "" {
				return
			}
			trace.from("imca", key, word)
			calcScore := func(target string) float64 {
				if suffixDiscount {
					table := float64(biScore) + 1.35*float64(triScore)
					bonus := 0.08 * table
					if bonus > 300 {
						bonus = 300
					}
					return 900 + bonus
				}
				return scoreNext(key, target, base, triScore, biScore, false)
			}
			rLen := assocRuneLen(word)
			if word != key && rLen <= 2 && !strings.HasSuffix(word, "了") && !strings.HasSuffix(word, "没") {
				rc, src, syls, exists := lookupMeta(word)
				standalone := e.assoc.allowsStandalone(prevWord, key, word, biScore)
				if !exists || !e.dict.assocNextAllowed(key, word, Entry{Word: word, RawCost: rc, Src: src}, standalone) {
					return
				}
				addMeta(word, syls, src, calcScore(word))
				return
			}
			norm, ent, ok := e.dict.normalizeAssocSuffix(key, word)
			if !ok {
				rc, src, syls, exists := lookupMeta(word)
				if !exists || !e.dict.assocNextOK(key, word, Entry{Word: word, RawCost: rc, Src: src}) {
					return
				}
				addMeta(word, syls, src, calcScore(word))
				return
			}
			add(norm, ent, calcScore(norm))
		}
		for ki, key := range tryWords {
			suffixDiscount := ki > 0 && exactPhraseCount > 0
			keyHits := 0
			if prev2 != "" {
				for _, p2 := range prev2Keys {
					triHits := 0
					e.assoc.ForEachTrigram(p2, key, func(word string, score uint16) bool {
						triHits++
						keyHits++
						addAssocItem(key, word, score, sc.bi.score(e.assoc, key, word), 1200, suffixDiscount)
						return true
					})
					if triHits > 0 {
						break
					}
				}
			}
			covered := ki == 0 && user == nil && prev2 == "" && trace == nil
			e.assoc.ForEachBigram(key, func(word string, score uint16) bool {
				keyHits++
				addAssocItem(key, word, 0, score, 1100, suffixDiscount)
				if covered {
					i, found := index[word]
					covered = found && ranked[i].score >= 4000+float64(score)
				}
				return true
			})
			if keyHits > 0 {
				exactCovered = covered
				break
			}
		}
	}
	for _, key := range tryWords {
		if bg == nil {
			break
		}
		prevID, ok := bg.WordID(key)
		if !ok || prevID <= 0 {
			continue
		}
		if key == prevWord && exactCovered && e.imar.fallbackCannotEnter(prevWord, ranked, limit) {
			break
		}
		added := 0
		visitRight := func(curID int, cost float64) {
			word, ok := bg.WordByID(curID)
			if !ok || word == "" || word == key || word == prevWord {
				return
			}
			rc, src, syls, found := lookupMeta(word)
			if !found || !e.dict.assocNextOK(key, word, Entry{Word: word, RawCost: rc, Src: src}) {
				return
			}
			joined := hasJoinedWord(key, word)
			var biScore, triScore uint16
			if e.assoc != nil {
				biScore = sc.bi.score(e.assoc, key, word)
				triScore = e.assoc.TrigramScore(prev2, key, word)
			}
			trace.from("imcb", key, word)
			addMeta(word, syls, src, scoreNext(key, word, assocBigramScore(rc, cost, joined), triScore, biScore, false))
			added++
		}
		// A suffix may have thousands of IMCB successors even when an
		// exact IMCA head already filled the page. Probe every possible
		// high-scoring intersection before deciding whether to scan it.
		if prev2 == "" && user == nil && trace == nil && e.assoc != nil && bg.HasStaticVocab() && len(bg.dynWordID) == 0 && len(assocConversationalBoostMap[key]) == 0 {
			if lo, hi, ok := bg.offsetRange(prevID); ok && hi-lo >= 64 {
				e.assoc.ForEachBigram(key, func(word string, score uint16) bool {
					if score == 0 {
						return true
					}
					if i, exists := index[word]; exists && ranked[i].score >= 4000+float64(score) {
						return true
					}
					if id, exists := bg.WordID(word); exists {
						if cost, hit := bg.FindBigramByID(prevID, id); hit {
							visitRight(id, cost)
						}
					}
					return true
				})
				if e.imar.fallbackCannotEnter(key, ranked, limit) {
					break
				}
			}
		}
		if ri, hasForEach := any(bg).(rightNeighborIter); hasForEach {
			ri.ForEachRight(prevID, func(curID int, cost float64) bool {
				visitRight(curID, cost)
				return true
			})
		} else {
			for _, curID := range bg.RightValues(prevID) {
				cost, hit := bg.FindBigramByID(prevID, curID)
				if !hit {
					continue
				}
				visitRight(curID, cost)
			}
		}
		if added > 0 || len(ranked) >= limit {
			break
		}
	}
	repeats = assocRepeatGuard{} // Preserve explicit user continuations.
	for _, ent := range user.continuations(prevWord) {
		sc.personalized = true
		add(ent.Word, ent, ent.Score)
	}
	sc.ranked = ranked
	if len(ranked) == 0 {
		return nil
	}
	sortAssocCandidates(ranked)
	if samples != nil {
		*samples = e.scoreAssocRows(prevWord, sc, phraseCount, trace)
		return nil
	}
	if prev2 == "" && !sc.personalized && e.imar.active() {
		e.scoreAssocRows(prevWord, sc, phraseCount, nil)
	}
	diversifyAssocRanked(ranked, limit)
	outLen := len(ranked)
	if limit > 0 && outLen > limit {
		outLen = limit
	}
	out := make([]Candidate, outLen)
	for i := 0; i < outLen; i++ {
		item := ranked[i]
		syls := item.syls
		if syls == nil {
			if ent, ok := e.dict.LookupWord(item.word); ok {
				syls = ent.Syls
			}
		}
		out[i] = Candidate{
			Word:    item.word,
			Pinyin:  strings.Join(syls, " "),
			Score:   item.score,
			Src:     item.src,
			Full:    true,
			Aligned: true,
		}
	}
	return cloneCandidatesToHeap(out)
}

func sortAssocCandidates(ranked []assocScored) {
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].cost != ranked[j].cost {
			return ranked[i].cost < ranked[j].cost
		}
		return ranked[i].word < ranked[j].word
	})
}

// diversifyAssocRanked gently caps near-duplicate 3+-rune candidates that share
// the exact same 2-rune prefix (keeping at most 2 in the primary block and
// demoting 3rd+ clones behind distinct continuations). Index 0 and 1–2 rune
// candidates are never reordered.
func diversifyAssocRanked(ranked []assocScored, limit int) {
	if len(ranked) <= 3 || limit <= 3 {
		return
	}
	scanEnd := len(ranked)
	if scanEnd > limit*2 {
		scanEnd = limit * 2
	}
	hasLong := false
	for i := 0; i < scanEnd; i++ {
		if assocRuneLen(ranked[i].word) >= 3 {
			hasLong = true
			break
		}
	}
	if !hasLong {
		return
	}
	prefixCounts := make(map[string]int, 16)
	if p0, ok := assocTwoRunePrefix(ranked[0].word); ok {
		prefixCounts[p0] = 1
	}
	primary := make([]assocScored, 1, scanEnd)
	primary[0] = ranked[0]
	var deferred []assocScored
	for i := 1; i < scanEnd; i++ {
		item := ranked[i]
		if pfx, ok := assocTwoRunePrefix(item.word); ok {
			if prefixCounts[pfx] >= 2 {
				deferred = append(deferred, item)
				continue
			}
			prefixCounts[pfx]++
		}
		primary = append(primary, item)
	}
	if len(deferred) == 0 {
		return
	}
	n := copy(ranked, primary)
	copy(ranked[n:], deferred)
}

func assocTwoRunePrefix(w string) (string, bool) {
	r1, n1 := utf8.DecodeRuneInString(w)
	if r1 == utf8.RuneError && n1 <= 1 || n1 >= len(w) {
		return "", false
	}
	r2, n2 := utf8.DecodeRuneInString(w[n1:])
	if r2 == utf8.RuneError && n2 <= 1 || n1+n2 >= len(w) {
		return "", false
	}
	return w[:n1+n2], true
}

func assocLookupKeys(prevWord string) []string {
	keys := []string{prevWord}
	rs := []rune(prevWord)
	for n := 4; n >= 2; n-- {
		if len(rs) > n {
			suf := string(rs[len(rs)-n:])
			if suf != prevWord {
				keys = append(keys, suf)
			}
		}
	}
	return keys
}

// NewSession 创建绑定到本引擎的独立输入会话（每个应用窗口/输入框一个）。
func (e *Engine) NewSession() *Session {
	e.mu.RLock()
	ps := e.cfg.PageSize
	e.mu.RUnlock()
	return &Session{
		engine:   e,
		pageSize: ps,
	}
}

// ---------- Viterbi lattice ----------

type node struct {
	entry    Entry
	start    int32
	end      int32
	fuzzy    int32
	bigramID int32
	backptr  int32
	bestCost float64
}

const (
	fuzzyEditCost         = 1.0
	singleSylSplitPenalty = 0.70 // 无显式分隔符的合法单音节拆成多音节时的轻微惩罚（tian→天 > 提案）
	charReward            = 0.7
	beamWidth             = 40 // 中间层 Viterbi beam 宽度（保证前 20 全句候选无损且长句 O(N) 有界）
)

type convertScratch struct {
	arena     []node
	layers    [][]int32
	pathBuf   []int32
	entryBuf  []Entry
	sylArena  []string
	wordBuf   []byte
	pyBuf     []byte
	wordArena []byte
	pyArena   []byte
	merged    map[string]int32
	recs      []candRec
	exact     []Candidate
	cont      []Candidate
	prefix    []Candidate
	exactF    []FeatEntry
	contF     []FeatEntry
	prefixF   []FeatEntry
}

func (sc *convertScratch) internWordBytes(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	off := len(sc.wordArena)
	sc.wordArena = append(sc.wordArena, b...)
	return unsafe.String(&sc.wordArena[off], len(b))
}

func (sc *convertScratch) internPyBytes(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	off := len(sc.pyArena)
	sc.pyArena = append(sc.pyArena, b...)
	return unsafe.String(&sc.pyArena[off], len(b))
}

var convertScratchPool = sync.Pool{
	New: func() any {
		return &convertScratch{
			arena:     make([]node, 0, 512),
			layers:    make([][]int32, 0, 32),
			pathBuf:   make([]int32, 0, 32),
			entryBuf:  make([]Entry, 0, 64),
			sylArena:  make([]string, 0, 512),
			wordBuf:   make([]byte, 0, 128),
			pyBuf:     make([]byte, 0, 128),
			wordArena: make([]byte, 0, 2048),
			pyArena:   make([]byte, 0, 2048),
			merged:    make(map[string]int32, 128),
			recs:      make([]candRec, 0, 128),
			exact:     make([]Candidate, 0, 128),
			cont:      make([]Candidate, 0, 64),
			prefix:    make([]Candidate, 0, 32),
			exactF:    make([]FeatEntry, 0, 128),
			contF:     make([]FeatEntry, 0, 64),
			prefixF:   make([]FeatEntry, 0, 32),
		}
	},
}

func acquireConvertScratch() *convertScratch {
	return convertScratchPool.Get().(*convertScratch)
}

func releaseConvertScratch(sc *convertScratch) {
	// 清空池内对外部字符串的引用，避免长期保活大内存；超大缓冲直接丢弃给 GC。
	if cap(sc.arena) > 8192 {
		sc.arena = make([]node, 0, 512)
	} else {
		clear(sc.arena)
		sc.arena = sc.arena[:0]
	}
	if cap(sc.layers) > 128 {
		sc.layers = make([][]int32, 0, 32)
	} else {
		for i := range sc.layers {
			if cap(sc.layers[i]) > 512 {
				sc.layers[i] = nil
			} else {
				sc.layers[i] = sc.layers[i][:0]
			}
		}
		sc.layers = sc.layers[:0]
	}
	if cap(sc.entryBuf) > 2048 {
		sc.entryBuf = make([]Entry, 0, 64)
	} else {
		clear(sc.entryBuf)
		sc.entryBuf = sc.entryBuf[:0]
	}
	if cap(sc.sylArena) > 4096 {
		sc.sylArena = make([]string, 0, 512)
	} else {
		clear(sc.sylArena)
		sc.sylArena = sc.sylArena[:0]
	}
	if len(sc.merged) > 2048 {
		sc.merged = make(map[string]int32, 128)
	} else {
		clear(sc.merged)
	}
	if cap(sc.recs) > 2048 {
		sc.recs = make([]candRec, 0, 128)
	} else {
		clear(sc.recs)
		sc.recs = sc.recs[:0]
	}
	resetCands := func(s []Candidate, capLim int) []Candidate {
		if cap(s) > capLim {
			return make([]Candidate, 0, 64)
		}
		clear(s)
		return s[:0]
	}
	resetFeats := func(s []FeatEntry, capLim int) []FeatEntry {
		if cap(s) > capLim {
			return make([]FeatEntry, 0, 64)
		}
		clear(s)
		return s[:0]
	}
	sc.exact = resetCands(sc.exact, 2048)
	sc.cont = resetCands(sc.cont, 512)
	sc.prefix = resetCands(sc.prefix, 512)
	sc.exactF = resetFeats(sc.exactF, 2048)
	sc.contF = resetFeats(sc.contF, 512)
	sc.prefixF = resetFeats(sc.prefixF, 512)
	sc.pathBuf = sc.pathBuf[:0]
	sc.wordBuf = sc.wordBuf[:0]
	sc.pyBuf = sc.pyBuf[:0]
	if cap(sc.wordArena) > 64<<10 {
		sc.wordArena = make([]byte, 0, 2048)
	} else {
		sc.wordArena = sc.wordArena[:0]
	}
	if cap(sc.pyArena) > 64<<10 {
		sc.pyArena = make([]byte, 0, 2048)
	} else {
		sc.pyArena = sc.pyArena[:0]
	}
	convertScratchPool.Put(sc)
}

type featInput struct {
	runeCount int    // 路径各词 rune 数之和（整句词长）→ f[2]
	sylCount  int    // 路径音节总数 → f[24]
	rawCost   int    // 路径有效 RawCost 均值（454..2046 同域；0=全缺失）→ f[23]/f[25]
	pathCosts [5]int // 阅读顺序前 5 词 RawCost（0=缺失，转 2000 哨兵）→ f[82..86]
	pathN     int    // 路径词数（pathCosts 有效长度，≤5）
}

type candRec struct {
	c       Candidate
	literal bool
	full    bool
	aligned bool
	extra   int
	feat    featInput
}

// firstTwoRunes 在单词 >= 3 个汉字（UTF-8 >= 7 字节）时零堆分配切片前 2 个汉字，供复合词前缀搭配回退（如 深圳市→深圳）。
func firstTwoRunes(s string) (string, bool) {
	if len(s) < 7 {
		return "", false
	}
	_, w1 := utf8.DecodeRuneInString(s)
	if w1 <= 0 || w1 >= len(s) {
		return "", false
	}
	_, w2 := utf8.DecodeRuneInString(s[w1:])
	if w2 <= 0 || w1+w2 >= len(s) {
		return "", false
	}
	return s[:w1+w2], true
}

// lastTwoRunes 在单词 >= 3 个汉字时零堆分配切片末尾 2 个汉字，供前文复合词后缀搭配回退（如 买一台→一台）。
func lastTwoRunes(s string) (string, bool) {
	if len(s) < 7 {
		return "", false
	}
	_, wLast := utf8.DecodeLastRuneInString(s)
	if wLast <= 0 || wLast >= len(s) {
		return "", false
	}
	rem := len(s) - wLast
	_, wPrev := utf8.DecodeLastRuneInString(s[:rem])
	if wPrev <= 0 || rem-wPrev <= 0 {
		return "", false
	}
	return s[rem-wPrev:], true
}

// findBigramWithBackoff 查找 (prev→cur) 的搭配代价；精确未命中时支持 3+ 字复合词的 2 字前缀/后缀 0.75x 回退。
func findBigramWithBackoff(bg *Bigram, prevID int, prevWord string, curID int, curWord string, fb float64) (float64, bool) {
	if bg == nil {
		return fb, false
	}
	if prevID > 0 && curID > 0 {
		if c, ok := bg.FindBigramByID(prevID, curID); ok {
			return c, true
		}
	}
	if prevID > 0 {
		if pref2, ok := firstTwoRunes(curWord); ok {
			if prefID, ok := bg.WordID(pref2); ok && prefID > 0 {
				if c, ok := bg.FindBigramByID(prevID, prefID); ok {
					return fb + 0.75*(c-fb), true
				}
			}
		}
	}
	if curID > 0 {
		if suf2, ok := lastTwoRunes(prevWord); ok {
			if sufID, ok := bg.WordID(suf2); ok && sufID > 0 {
				if c, ok := bg.FindBigramByID(sufID, curID); ok {
					return fb + 0.75*(c-fb), true
				}
			}
		}
	}
	return fb, false
}

// Convert 是面向低层调用与测试的无状态转换入口（使用默认配置，不启用 MLP 重排）。
func Convert(keys string, dict *Dict, user *UserDict) []Candidate {
	return ConvertWithMLP(keys, dict, user, nil)
}

// ConvertWithMLP 是显式传入 MLP 模型的无状态转换入口（mlp == nil 时退回基线排序）。
func ConvertWithMLP(keys string, dict *Dict, user *UserDict, mlp *RerankMLP) []Candidate {
	if dict != nil && dict.dirtySort {
		dict.Finalize()
	}
	cfg := DefaultConfig()
	out := convertInternal(keys, "", 0, dict, user, mlp, cfg)
	return user.personalize(keys, "", out, cfg)
}

func convertInternal(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config) []Candidate {
	out := convertDecoded(keys, prevWord, contextLen, dict, user, mlp, cfg)
	normalized := normalizeKeys(keys)
	wideContext := prevWord != "" && isSingleSyllableInput(normalized, cfg)
	// 无前文的极短输入大多还处在逐键输入过程；短串的键盘纠错收益低而
	// 枚举占比高。有前文时仍允许短串借助 bigram 找到“很好吃”这类搭配；
	// 首键误触 v 的 3 字母无候选输入（如 vhi→吃）由于不构成任何合法拼音或 v 模式拆字，允许直接回退纠错。
	allowShortVTypo := len(out) == 0 && len(normalized) == 3 && normalized[0] == 'v'
	if !cfg.EnableTypoCorrection || (prevWord == "" && len(normalized) < 4 && !allowShortVTypo) || !shouldTryTypoCorrectionWithContext(out, normalized, prevWord, dict) {
		return out
	}
	corrections := keyboardCorrections(out, keys, prevWord, contextLen, dict, user, mlp, cfg, wideContext)
	showLimit := maxKeyboardShown
	if wideContext {
		// 有前文时先保留更多纠错候选，让后置的 bigram 重排能发现
		// “很好吃/很好睡”这类虽无原样分优势、但搭配成立的候选。
		showLimit = maxKeyboardKeep
	}
	return mergeCorrectionCandidatesWithKeys(out, corrections, cfg, showLimit, normalized)
}

// convertDecoded 返回只含正常解码（不递归运行键盘纠错）的候选。最终 Score
// 由 finalizePresentationScores 统一成单调的展示分；MLP/词频等原始分值仍
// 保留在内部 rankScore 中，供纠错与正常路径在同一量纲上比较。
func convertDecoded(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config) []Candidate {
	out := convertDecodedRawOpts(keys, prevWord, contextLen, dict, user, mlp, cfg, false)
	maxOut := cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}
	if len(out) > maxOut {
		out = out[:maxOut]
	}
	finalizePresentationScores(out)
	return out
}

// convertDecodedAlignedOnly 专供键盘纠错探针使用：仅收集、排序并 MLP 重排 full && aligned 候选，
// 跳过前缀与续写候选的字符串拼接、特征提取与 MLP 前向推理。
func convertDecodedAlignedOnly(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config) []Candidate {
	out := convertDecodedRawOpts(keys, prevWord, contextLen, dict, user, mlp, cfg, true)
	maxOut := cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}
	if len(out) > maxOut {
		out = out[:maxOut]
	}
	finalizePresentationScores(out)
	return out
}

func convertDecodedRaw(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config) []Candidate {
	return convertDecodedRawOpts(keys, prevWord, contextLen, dict, user, mlp, cfg, false)
}

func convertDecodedRawOpts(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config, alignedOnly bool) []Candidate {
	return convertDecodedRawInspect(keys, prevWord, contextLen, dict, user, mlp, cfg, alignedOnly, nil)
}

func convertDecodedRawInspect(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config, alignedOnly bool, inspect func([3]rerankInput)) []Candidate {
	syls := normalizeKeys(keys)
	if syls == "" {
		return nil
	}
	segmentations := segmentSyllablesForConfig(syls, cfg)
	if len(segmentations) == 0 {
		if alignedOnly || cfg.DisableAbbreviations {
			return nil
		}
		return cloneCandidatesToHeap(convertAbbreviations(syls, dict, user, cfg))
	}

	isExactSingleSyl := !strings.ContainsAny(keys, "' \t") && (sylSet[syls] || orthographicUmlautOf(syls) != "")
	hasSys := dict != nil && dict.hasSys
	useMLP := mlp != nil && cfg.EnableRerank
	var bg *Bigram
	if dict != nil {
		bg = dict.bigram
	}
	prevBigramID := 0
	if prevWord != "" && bg != nil {
		prevBigramID, _ = bg.WordID(prevWord)
	}

	// 精确转移下界（用于有序 prevLayer 的数学无损提前剪枝）
	minTrans := 0.0
	fallbackCost := DefaultBigramCost
	fallbackTrans := 1.0
	if bg != nil {
		fallbackCost = bg.fallbackCost()
		fallbackTrans = fallbackCost / costScale
		minTrans = bg.minCost / costScale
		if minTrans > fallbackTrans {
			minTrans = fallbackTrans
		}
	} else if dict.hasWords() {
		minTrans = 0.2
	}

	maxOut := cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}
	finalBeam := maxOut * 8
	if finalBeam < 160 {
		finalBeam = 160
	}

	sc := acquireConvertScratch()
	defer releaseConvertScratch(sc)

	merged := sc.merged
	consider := func(ndIdx int32, seg Seg, full bool) {
		if ndIdx < 0 {
			return
		}
		arena := sc.arena
		nd := &arena[ndIdx]
		if nd.bestCost >= 1e18 {
			return
		}

		// 单趟回溯路径到复用缓冲 pathBuf，先用零分配 wordBuf 做去重与优劣判断。
		path := sc.pathBuf[:0]
		for cur := ndIdx; cur >= 0; {
			cnd := &arena[cur]
			if cnd.start == cnd.end {
				break
			}
			path = append(path, cur)
			cur = cnd.backptr
		}
		sc.pathBuf = path
		if len(path) == 0 {
			return
		}

		var singleWord string
		var wordBuf []byte
		sylCnt := 0
		rawCostAvg := 0
		src := SourcePhrase
		hasUser, hasSysNode, literal := false, false, false
		if len(path) == 1 {
			e := &arena[path[0]].entry
			singleWord = e.Word
			if singleWord == "" {
				return
			}
			sylCnt = len(e.Syls)
			rawCostAvg = int(e.RawCost)
			if e.Src < 0 {
				literal = true
				src = SourceRaw
			} else if e.Src == SourceUser {
				src = SourceUser
			} else if e.Src == SourceSys {
				src = SourceSys
			}
		} else {
			wordBuf = sc.wordBuf[:0]
			rcSum, rcCnt := 0, 0
			for i := len(path) - 1; i >= 0; i-- {
				e := &arena[path[i]].entry
				wordBuf = append(wordBuf, e.Word...)
				sylCnt += len(e.Syls)
				if e.RawCost > 0 {
					rcSum += int(e.RawCost)
					rcCnt++
				}
				if e.Src < 0 {
					literal = true
				} else if e.Src == SourceUser {
					hasUser = true
				} else if e.Src == SourceSys {
					hasSysNode = true
				}
			}
			if rcCnt > 0 {
				rawCostAvg = rcSum / rcCnt
			}
			sc.wordBuf = wordBuf
			if len(wordBuf) == 0 {
				return
			}
			if hasUser {
				src = SourceUser
			} else if hasSysNode {
				src = SourceSys
			} else if literal {
				src = SourceRaw
			}
		}

		ndEnd := int(nd.end)
		extra := sylCnt - ndEnd
		if extra < 0 {
			extra = 0
		}
		extends := pathExtends(nd, seg)
		aligned := full && !literal && extra == 0 && !extends
		if alignedOnly && !aligned {
			return
		}

		consumedKeys := sumU8(seg.RawLen, 0, ndEnd)
		if consumedKeys == 0 {
			consumedKeys = ndEnd * 2
		}
		consumedOffset := len(syls)
		if !full && ndEnd > 0 && ndEnd <= len(seg.RawEnd) {
			consumedOffset = seg.RawEnd[ndEnd-1]
		}

		score := float64(consumedKeys)*charReward - nd.bestCost
		if full && !literal {
			if aligned {
				score += 3.0
			} else {
				score += 1.2
			}
			// 无撇号的完整合法单音节（如 tian/yuan/yue/lian/jue/tuan）优先单字候选，压低未加撇号的双音节切分（ti'an→提案）
			if isExactSingleSyl && len(seg.Syls) >= 2 {
				score -= singleSylSplitPenalty
			}
		}

		// 零分配检查是否已存在且更优；落败候选直接返回，跳过字符串与特征分配。
		var oldIdx int32
		var exists bool
		if singleWord != "" {
			oldIdx, exists = merged[singleWord]
		} else {
			oldIdx, exists = merged[string(wordBuf)]
		}
		if exists {
			if !betterCandFields(literal, aligned, full, score, &sc.recs[oldIdx]) {
				return
			}
		}

		var pyStr string
		if len(path) == 1 && len(arena[path[0]].entry.Syls) == 1 {
			pyStr = arena[path[0]].entry.Syls[0]
		} else {
			pyBuf := sc.pyBuf[:0]
			firstSyl := true
			for i := len(path) - 1; i >= 0; i-- {
				for _, sy := range arena[path[i]].entry.Syls {
					if !firstSyl {
						pyBuf = append(pyBuf, ' ')
					}
					firstSyl = false
					pyBuf = append(pyBuf, sy...)
				}
			}
			sc.pyBuf = pyBuf
			pyStr = sc.internPyBytes(pyBuf)
		}

		var rec *candRec
		if exists {
			rec = &sc.recs[oldIdx]
			rec.c.Pinyin = pyStr
			rec.c.Score = score
			rec.c.rankScore = score
			rec.c.rawCost = rawCostAvg
			rec.c.Src = src
			rec.c.ConsumedChars = consumedOffset
			rec.c.Full = full
			rec.c.Aligned = aligned
			rec.literal = literal
			rec.full = full
			rec.aligned = aligned
			rec.extra = extra
			rec.feat = featInput{}
		} else {
			wordStr := singleWord
			if wordStr == "" {
				wordStr = sc.internWordBytes(wordBuf)
			}
			recIdx := int32(len(sc.recs))
			sc.recs = append(sc.recs, candRec{
				c: Candidate{
					Word:          wordStr,
					Pinyin:        pyStr,
					Score:         score,
					rankScore:     score,
					rawCost:       rawCostAvg,
					Src:           src,
					ConsumedChars: consumedOffset,
					Full:          full,
					Aligned:       aligned,
				},
				literal: literal, full: full, aligned: aligned, extra: extra,
			})
			merged[wordStr] = recIdx
			rec = &sc.recs[recIdx]
		}
		if useMLP {
			collectFeatInputPath(arena, path, &rec.feat)
		}
	}

	maxL := 0
	if dict != nil && dict.maxSyl > maxL {
		maxL = dict.maxSyl
	}
	if user != nil {
		if uMax := user.MaxSyl(); uMax > maxL {
			maxL = uMax
		}
	}

	minSegFuzzy := 1 << 30
	minSegLen := 1 << 30
	for _, seg := range segmentations {
		f := sumU8(seg.Fuzzy, 0, len(seg.Syls))
		if f < minSegFuzzy || (f == minSegFuzzy && len(seg.Syls) < minSegLen) {
			minSegFuzzy = f
			minSegLen = len(seg.Syls)
		}
	}

	hasUserWords := user != nil && user.Len() > 0
	longInput := len(syls) > 24 && len(segmentations) > 16
	evalExact, evalFuzzy := 0, 0

	for _, seg := range segmentations {
		toks := seg.Syls
		n := len(toks)
		segFuzzy := sumU8(seg.Fuzzy, 0, n)
		if longInput {
			if n > minSegLen+3 {
				continue
			}
			if segFuzzy == 0 {
				if evalExact >= 16 {
					continue
				}
				evalExact++
			} else {
				if evalFuzzy >= 8 {
					continue
				}
				evalFuzzy++
			}
		}

		// 重置并复用 arena 与 layers
		sc.arena = sc.arena[:0]
		if cap(sc.layers) < n+1 {
			sc.layers = make([][]int32, n+1)
		} else {
			sc.layers = sc.layers[:n+1]
		}
		for i := 0; i <= n; i++ {
			sc.layers[i] = sc.layers[i][:0]
		}
		// BOS 节点固定在 arena[0]
		sc.arena = append(sc.arena, node{backptr: -1, bestCost: 0})
		sc.layers[0] = append(sc.layers[0], 0)

		for i := 0; i < n; i++ {
			leaves := false
			for L := 1; L <= maxL && i+L <= n; L++ {
				span := toks[i : i+L]
				atTail := i+L == n
				partial := seg.Partial && atTail

				fCost := int32(sumU8(seg.Fuzzy, i, i+L))
				addEntries := func(es []Entry, limit int) {
					if len(es) == 0 {
						return
					}
					leaves = true
					if limit > 0 && len(es) > limit {
						es = es[:limit]
					}
					dst := i + L
					for idx := range es {
						e := es[idx]
						bid := int32(e.BigramID)
						if bid == 0 && bg != nil {
							if id, ok := bg.WordID(e.Word); ok {
								bid = int32(id)
							}
						}
						nodeID := int32(len(sc.arena))
						sc.arena = append(sc.arena, node{
							entry:    e,
							start:    int32(i),
							end:      int32(dst),
							fuzzy:    fCost,
							bigramID: bid,
							backptr:  -1,
							bestCost: 1e18,
						})
						sc.layers[dst] = append(sc.layers[dst], nodeID)
					}
				}

				lim := maxSpanNodes
				if i == 0 && L == n {
					lim = maxFullNodes
				}
				if hasUserWords {
					addEntries(user.lookupOptsLimit(span, partial, cfg.EnableFuzzy, cfg.EnableTypoCorrection, lim), lim)
				}
				if dict != nil {
					sc.entryBuf = dict.appendOptsLimitInto(sc.entryBuf[:0], span, partial, cfg.EnableFuzzy, cfg.EnableTypoCorrection, lim, &sc.sylArena)
					addEntries(sc.entryBuf, lim)
				}
				if atTail && !seg.Partial && (i == 0 || L >= 2) {
					if hasUserWords {
						addEntries(user.lookupContLimit(span, maxContKeep), maxContKeep)
					}
					if dict != nil {
						sc.entryBuf = dict.appendContInto(sc.entryBuf[:0], span, &sc.sylArena)
						addEntries(sc.entryBuf, maxContKeep)
					}
				}
			}
			if !leaves && i+1 <= n {
				syl := toks[i : i+1]
				e := Entry{Word: syl[0], Syls: syl, Score: 0.05, Src: SourceRaw}
				nodeID := int32(len(sc.arena))
				sc.arena = append(sc.arena, node{
					entry:    e,
					start:    int32(i),
					end:      int32(i + 1),
					fuzzy:    int32(sumU8(seg.Fuzzy, i, i+1)),
					backptr:  -1,
					bestCost: 1e18,
				})
				sc.layers[i+1] = append(sc.layers[i+1], nodeID)
			}
		}
		if len(sc.layers[n]) == 0 {
			continue
		}

		arena := sc.arena
		bosBaseCost := 1.0
		if hasSys {
			bosBaseCost = 0.0
		}
		hasByWord := dict.hasWords()

		for end := 1; end <= n; end++ {
			layer := sc.layers[end]
			for _, curIdx := range layer {
				cur := &arena[curIdx]
				prevLayer := sc.layers[cur.start]
				if len(prevLayer) == 0 {
					continue
				}
				nCost := nodeCost(cur.entry, hasSys) + float64(cur.fuzzy)*fuzzyUnitCost

				// 起点为 BOS：单前驱 O(1)。命中前文搭配（bi < fallbackCost）必须给负代价奖励，而非正代价惩罚！
				if cur.start == 0 {
					tc := bosBaseCost
					if prevWord != "" && bg != nil {
						if bi, ok := findBigramWithBackoff(bg, prevBigramID, prevWord, int(cur.bigramID), cur.entry.Word, fallbackCost); ok {
							tc = bosBaseCost + (bi-fallbackCost)/costScale
						}
					}
					cur.bestCost = nCost + tc
					cur.backptr = 0
					continue
				}

				// Bigram 模式下短词（< 3 字）且无 bigramID：全部前驱转移代价恒为 fallbackTrans，有序层首即最优 O(1)
				if bg != nil && cur.bigramID == 0 && len(cur.entry.Word) < 7 {
					p0 := prevLayer[0]
					if arena[p0].bestCost < 1e18 {
						cur.bestCost = arena[p0].bestCost + nCost + fallbackTrans
						cur.backptr = p0
					}
					continue
				}

				best := 1e18
				bestPrev := int32(-1)
				cID := int(cur.bigramID)
				curWord := cur.entry.Word
				for _, prevIdx := range prevLayer {
					prev := &arena[prevIdx]
					pCost := prev.bestCost
					if pCost >= 1e18 {
						break
					}
					// prevLayer 已按 bestCost 升序，下界无法优于当前最优时可无损提前结束
					if pCost+nCost+minTrans >= best {
						break
					}
					var tc float64
					if bg != nil {
						if bi, ok := findBigramWithBackoff(bg, int(prev.bigramID), prev.entry.Word, cID, curWord, fallbackCost); ok {
							tc = bi / costScale
						} else {
							tc = fallbackTrans
						}
					} else if hasByWord {
						w := prev.entry.Word + curWord
						if len([]rune(w)) >= 3 && dict.hasWord(w) {
							tc = 0.2
						} else {
							tc = 1.0
						}
					} else {
						tc = 1.0
					}
					if c := pCost + nCost + tc; c < best {
						best = c
						bestPrev = prevIdx
					}
				}
				cur.bestCost = best
				cur.backptr = bestPrev
			}

			// 升序排序以支持下一层下界剪枝，并对中间层应用 beam pruning
			if len(layer) > 1 {
				slices.SortFunc(layer, func(a, b int32) int {
					return cmp.Compare(arena[a].bestCost, arena[b].bestCost)
				})
			}
			if end < n && len(layer) > beamWidth {
				sc.layers[end] = layer[:beamWidth]
			} else if end == n && len(layer) > finalBeam {
				sc.layers[end] = layer[:finalBeam]
			}
		}

		for _, ndIdx := range sc.layers[n] {
			consider(ndIdx, seg, true)
		}
		if !alignedOnly && segFuzzy == minSegFuzzy && n == minSegLen {
			for end := 1; end < n; end++ {
				if len(sc.layers[end]) > 0 {
					consider(sc.layers[end][0], seg, false)
				}
			}
		}
	}

	cleanFull := false
	for i := range sc.recs {
		if sc.recs[i].full && !sc.recs[i].literal {
			cleanFull = true
			break
		}
	}
	exact := sc.exact[:0]
	cont := sc.cont[:0]
	prefix := sc.prefix[:0]
	exactF := sc.exactF[:0]
	contF := sc.contF[:0]
	prefixF := sc.prefixF[:0]
	var fu *featUser
	if useMLP {
		fu = newFeatUser(user)
	}
	for i := range sc.recs {
		rec := &sc.recs[i]
		if cleanFull && rec.literal {
			continue
		}
		switch {
		case rec.aligned:
			exact = append(exact, rec.c)
			if useMLP {
				exactF = append(exactF, rec.feat.featEntry(&rec.c, fu, contextLen))
			}
		case rec.full && !rec.literal && rec.extra <= maxContExtra:
			cont = append(cont, rec.c)
			if useMLP {
				contF = append(contF, rec.feat.featEntry(&rec.c, fu, contextLen))
			}
		case rec.full && !rec.literal:
		default:
			prefix = append(prefix, rec.c)
			if useMLP {
				prefixF = append(prefixF, rec.feat.featEntry(&rec.c, fu, contextLen))
			}
		}
	}
	sc.exact, sc.cont, sc.prefix = exact, cont, prefix
	sc.exactF, sc.contF, sc.prefixF = exactF, contF, prefixF

	if useMLP {
		sortCandsWithFeats(exact, exactF)
		sortCandsWithFeats(cont, contF)
		sortCandsWithFeats(prefix, prefixF)
		// 仅对可能进入最终候选窗口的头部候选做 MLP 重排，避免极端长句对数百尾部候选做无效前向计算。
		exactCap := maxOut * 6
		if exactCap < 128 {
			exactCap = 128
		}
		if len(exact) > exactCap {
			exact = exact[:exactCap]
			exactF = exactF[:exactCap]
		}
		auxCap := maxOut * 2
		if auxCap < 40 {
			auxCap = 40
		}
		if len(cont) > auxCap {
			cont = cont[:auxCap]
			contF = contF[:auxCap]
		}
		if len(prefix) > auxCap {
			prefix = prefix[:auxCap]
			prefixF = prefixF[:auxCap]
		}
		// 导出只读重排前的实际候选池，须在归还解码缓冲前完成快照。
		if inspect != nil {
			inspect([3]rerankInput{
				{"exact", exact, exactF},
				{"cont", cont, contF},
				{"prefix", prefix, prefixF},
			})
			return nil
		}
		rerankLayer(exact, exactF, mlp)
		rerankLayer(cont, contF, mlp)
		rerankLayer(prefix, prefixF, mlp)
	} else {
		sortCands(exact)
		sortCands(cont)
		sortCands(prefix)
	}

	if len(exact) > 0 && len(cont) > 3 {
		cont = cont[:3]
	}
	totalAvail := len(exact) + len(cont) + len(prefix)
	if totalAvail == 0 {
		return nil
	}
	outCap := totalAvail
	if outCap > maxOut {
		outCap = maxOut
	}
	out := make([]Candidate, 0, outCap)

	// 保留至少 3 个（若存在）最高分前缀候选，确保长句输入（如 4 音节以上）仍可通过 Session 进行逐词部分选词；
	// 当 full 候选本身不足 headCap 时，剩余名额全部补给 prefix 候选。
	if totalAvail > maxOut && len(prefix) > 0 && maxOut >= 10 {
		reserve := len(prefix)
		if reserve > 3 {
			reserve = 3
		}
		headCap := maxOut - reserve
		for _, c := range exact {
			if len(out) >= headCap {
				break
			}
			if c.Full {
				out = append(out, c)
			}
		}
		for _, c := range cont {
			if len(out) >= headCap {
				break
			}
			if c.Full {
				out = append(out, c)
			}
		}
		keepPrefix := maxOut - len(out)
		if keepPrefix > len(prefix) {
			keepPrefix = len(prefix)
		}
		out = append(out, prefix[:keepPrefix]...)
		return cloneCandidatesToHeap(out)
	}

	out = append(out, exact...)
	if len(out) < outCap {
		rem := outCap - len(out)
		if rem > len(cont) {
			rem = len(cont)
		}
		out = append(out, cont[:rem]...)
	}
	if len(out) < outCap {
		rem := outCap - len(out)
		if rem > len(prefix) {
			rem = len(prefix)
		}
		out = append(out, prefix[:rem]...)
	}
	return cloneCandidatesToHeap(out)
}

func betterCandFields(literal, aligned, full bool, score float64, old *candRec) bool {
	if literal != old.literal {
		return !literal
	}
	if aligned != old.aligned {
		return aligned
	}
	if full != old.full {
		return full
	}
	return score > old.c.Score
}

func sumU8(mask []uint8, start, end int) int {
	n := 0
	for i := start; i < end && i < len(mask); i++ {
		n += int(mask[i])
	}
	return n
}

func lessCandFeat(a, b *Candidate) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.Word < b.Word
}

// sortCandsWithFeats 原地同步排序候选与特征切片（零接口装箱、零辅助缓冲分配）。
// 调用方（convertDecodedRaw / train_export）已按 Word 去重，(Score DESC, Word ASC) 构成严格全序。
func sortCandsWithFeats(out []Candidate, feats []FeatEntry) {
	n := len(out)
	if n <= 1 {
		return
	}
	if len(feats) != n {
		sortCands(out)
		return
	}
	quickSortCandsWithFeats(out, feats, 0, n-1)
}

func quickSortCandsWithFeats(out []Candidate, feats []FeatEntry, lo, hi int) {
	for hi-lo > 12 {
		mid := int(uint(lo+hi) >> 1)
		// Median-of-three pivot selection on (lo, mid, hi).
		if lessCandFeat(&out[mid], &out[lo]) {
			out[lo], out[mid] = out[mid], out[lo]
			feats[lo], feats[mid] = feats[mid], feats[lo]
		}
		if lessCandFeat(&out[hi], &out[lo]) {
			out[lo], out[hi] = out[hi], out[lo]
			feats[lo], feats[hi] = feats[hi], feats[lo]
		}
		if lessCandFeat(&out[hi], &out[mid]) {
			out[mid], out[hi] = out[hi], out[mid]
			feats[mid], feats[hi] = feats[hi], feats[mid]
		}
		pivot := out[mid]
		i, j := lo, hi
		for {
			for lessCandFeat(&out[i], &pivot) {
				i++
			}
			for lessCandFeat(&pivot, &out[j]) {
				j--
			}
			if i >= j {
				break
			}
			out[i], out[j] = out[j], out[i]
			feats[i], feats[j] = feats[j], feats[i]
			i++
			j--
		}
		// Recurse on smaller partition, tail-loop on larger partition (O(log N) stack).
		if j-lo < hi-i {
			if lo < j {
				quickSortCandsWithFeats(out, feats, lo, j)
			}
			lo = i
		} else {
			if i < hi {
				quickSortCandsWithFeats(out, feats, i, hi)
			}
			hi = j
		}
	}
	for i := lo + 1; i <= hi; i++ {
		c := out[i]
		f := feats[i]
		j := i - 1
		for j >= lo && lessCandFeat(&c, &out[j]) {
			out[j+1] = out[j]
			feats[j+1] = feats[j]
			j--
		}
		out[j+1] = c
		feats[j+1] = f
	}
}

func sortCands(out []Candidate) {
	if len(out) <= 1 {
		return
	}
	slices.SortFunc(out, func(a, b Candidate) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Word, b.Word)
	})
}

func (fi *featInput) featEntry(c *Candidate, fu *featUser, contextLen int) FeatEntry {
	n := fi.pathN
	if n > 5 {
		n = 5
	}
	var pc []int
	if n > 0 {
		pc = fi.pathCosts[:n]
	}
	return FeatEntry{
		Word:       c.Word,
		Pinyin:     c.Pinyin,
		Src:        c.Src,
		RuneCount:  fi.runeCount,
		SylCount:   fi.sylCount,
		RawCost:    fi.rawCost,
		PathCosts:  pc,
		UserCount:  fu.count(c.Word),
		ContextLen: contextLen,
	}
}

func collectFeatInputPath(arena []node, path []int32, fi *featInput) {
	sum, cnt, slot := 0, 0, 0
	for i := len(path) - 1; i >= 0; i-- {
		e := &arena[path[i]].entry
		fi.runeCount += len([]rune(e.Word))
		fi.sylCount += len(e.Syls)
		if slot < 5 {
			fi.pathCosts[slot] = int(e.RawCost)
			fi.pathN = slot + 1
			slot++
		}
		if e.RawCost > 0 {
			sum += int(e.RawCost)
			cnt++
		}
	}
	if cnt > 0 {
		fi.rawCost = sum / cnt
	}
}

func pathExtends(nd *node, seg Seg) bool {
	if int(nd.end) != len(seg.Syls) {
		return false
	}
	covered := seg.Syls[nd.start:nd.end]
	e := &nd.entry
	if len(e.Syls) != len(covered) {
		return len(e.Syls) > len(covered)
	}
	return seg.Partial && e.Syls[len(e.Syls)-1] != covered[len(covered)-1]
}

func nodeCost(e Entry, hasSys bool) float64 {
	if e.RawCost > 0 {
		return e.RawCost / costScale
	}
	if hasSys && e.Src == SourcePhrase {
		return 2.4 + 10.0/(1.0+e.Score)
	}
	return 10.0 / (1.0 + e.Score)
}

// finalizePresentationScores 保留已有候选顺序，同时把公开 Score 变成严格
// 递减的展示排序分。原分（MLP 或词频分）只作为一个有界的次序扰动嵌入，
// 不再直接暴露为可跨来源比较的“概率”。这样候选数组、分页与 Score 的
// “越大越优”承诺一致；内部排序仍使用独立的 rankScore。
func finalizePresentationScores(out []Candidate) {
	n := len(out)
	if n == 0 {
		return
	}
	for i := range out {
		old := out[i].Score
		bonus := 0.5
		switch {
		case math.IsNaN(old):
			bonus = 0.5
		case math.IsInf(old, 1):
			bonus = 1
		case math.IsInf(old, -1):
			bonus = 0
		default:
			bonus = 0.5 + math.Atan(old)/math.Pi
		}
		out[i].Score = float64(n-i) + bonus
	}
}
