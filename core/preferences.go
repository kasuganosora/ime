package imecore

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kasuganosora/ime/internal/fileutil"
	"github.com/longbridgeapp/opencc"
)

// Preferences is the on-disk contract between the standalone settings UI and
// the desktop engines. Missing fields keep their defaults on upgrades.
type Preferences struct {
	PageSize           int  `json:"page_size"`
	English            bool `json:"english"`
	FullWidth          bool `json:"full_width"`
	ASCIIPunctuation   bool `json:"ascii_punctuation"`
	Traditional        bool `json:"traditional"`
	Vertical           bool `json:"vertical"`
	ShowPinyin         bool `json:"show_pinyin"`
	LongPinyinFirst    bool `json:"long_pinyin_first"`
	Personalize        bool `json:"personalize"`
	Learn              bool `json:"learn"`
	LearnPhrases       bool `json:"learn_phrases"`
	LearnContext       bool `json:"learn_context"`
	Abbreviations      bool `json:"abbreviations"`
	VMode              bool `json:"v_mode"`
	TypoCorrection     bool `json:"typo_correction"`
	PreferCorrection   bool `json:"prefer_correction"`
	Fuzzy              bool `json:"fuzzy"`
	Association        bool `json:"association"`
	Rerank             bool `json:"rerank"`
	ShiftSwitch        bool `json:"shift_switch"`
	CtrlSpaceSwitch    bool `json:"ctrl_space_switch"`
	JAPageSize         int  `json:"ja_page_size"`
	JAEnglish          bool `json:"ja_english"`
	JAFullWidth        bool `json:"ja_full_width"`
	JAASCIIPunctuation bool `json:"ja_ascii_punctuation"`
	JAShowReading      bool `json:"ja_show_reading"`
}

func DefaultPreferences() Preferences {
	cfg := DefaultConfig()
	return Preferences{
		PageSize:         cfg.PageSize,
		Abbreviations:    !cfg.DisableAbbreviations,
		VMode:            !cfg.DisableVMode,
		TypoCorrection:   cfg.EnableTypoCorrection,
		PreferCorrection: cfg.PreferCorrection,
		Fuzzy:            cfg.EnableFuzzy,
		Association:      cfg.EnableAssoc,
		Rerank:           cfg.EnableRerank,
		Personalize:      !cfg.DisablePersonalization,
		Learn:            true,
		LearnPhrases:     true,
		LearnContext:     true,
		ShiftSwitch:      true,
		CtrlSpaceSwitch:  true,
		JAPageSize:       9,
	}
}

func preferencesFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "imecore", "preferences.json"), nil
}

func (p Preferences) validate() error {
	if p.PageSize < 1 || p.PageSize > 9 {
		return errors.New("每页候选数必须在 1 到 9 之间")
	}
	if p.English && !p.ShiftSwitch && !p.CtrlSpaceSwitch {
		return errors.New("英文启动时请至少保留一种中英文切换方式")
	}
	return nil
}

func (p Preferences) validateJapanese() error {
	if p.JAPageSize < 1 || p.JAPageSize > 9 {
		return errors.New("日语每页候选数必须在 1 到 9 之间")
	}
	if p.JAEnglish && !p.ShiftSwitch && !p.CtrlSpaceSwitch {
		return errors.New("日语英文启动时请至少保留一种切换方式")
	}
	return nil
}

func (p Preferences) validateAll() error {
	if err := p.validate(); err != nil {
		return err
	}
	return p.validateJapanese()
}

// decodePreferences keeps the Japanese field group independently decodable.
// A malformed ja_* value or invalid Japanese-only combination falls back to
// the Japanese defaults without discarding valid Chinese preferences.
func decodePreferences(data []byte) (Preferences, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return DefaultPreferences(), err
	}
	base := make(map[string]json.RawMessage, len(raw))
	ja := make(map[string]json.RawMessage)
	for key, value := range raw {
		if strings.HasPrefix(strings.ToLower(key), "ja_") {
			ja[key] = value
		} else {
			base[key] = value
		}
	}
	baseData, err := json.Marshal(base)
	if err != nil {
		return DefaultPreferences(), err
	}
	p := DefaultPreferences()
	if err := json.Unmarshal(baseData, &p); err != nil {
		return DefaultPreferences(), err
	}
	if err := p.validate(); err != nil {
		return DefaultPreferences(), err
	}
	if len(ja) == 0 {
		return p, nil
	}
	jaData, err := json.Marshal(ja)
	if err != nil {
		return p, nil
	}
	jp := DefaultPreferences()
	if err := json.Unmarshal(jaData, &jp); err != nil {
		return p, nil
	}
	candidate := p
	candidate.JAPageSize = jp.JAPageSize
	candidate.JAEnglish = jp.JAEnglish
	candidate.JAFullWidth = jp.JAFullWidth
	candidate.JAASCIIPunctuation = jp.JAASCIIPunctuation
	candidate.JAShowReading = jp.JAShowReading
	if err := candidate.validateJapanese(); err != nil {
		return p, nil
	}
	return candidate, nil
}

func LoadPreferences() (Preferences, error) {
	p := DefaultPreferences()
	path, err := preferencesFile()
	if err != nil {
		return p, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	return decodePreferences(data)
}

func (p Preferences) Save() error {
	if err := p.validateAll(); err != nil {
		return err
	}
	path, err := preferencesFile()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return err
	}
	return fileutil.WriteAtomic(path, buf.Bytes(), 0o600, 0o700, true)
}

func (p Preferences) withoutJapanese() Preferences {
	p.JAPageSize = 0
	p.JAEnglish = false
	p.JAFullWidth = false
	p.JAASCIIPunctuation = false
	p.JAShowReading = false
	return p
}

// ApplyPreferences only resets runtime toggles when the corresponding default
// has changed. Refocusing an editor must preserve a manual width switch, and
// Japanese-only preference updates must not disturb a Chinese session.
func (s *Session) ApplyPreferences(p Preferences) {
	if s == nil || s.engine == nil || p.validate() != nil {
		return
	}
	zh := p.withoutJapanese()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.engine.applyPreferences(zh)
	if s.prefs == nil || s.prefs.FullWidth != zh.FullWidth {
		s.fullWidth = zh.FullWidth
	}
	if s.prefs == nil || s.prefs.ASCIIPunctuation != zh.ASCIIPunctuation {
		s.asciiPunct = zh.ASCIIPunctuation
		s.singleQuote, s.doubleQuote = false, false
	}
	if s.prefs == nil || s.prefs.Traditional != zh.Traditional {
		s.traditional = zh.Traditional
	}
	if s.prefs != nil && *s.prefs == zh {
		return
	}
	s.prefs = &zh
	s.pageSize = zh.PageSize
	s.refreshLocked()
}

func (e *Engine) applyPreferences(p Preferences) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.PageSize = p.PageSize
	e.cfg.EnableFuzzy = p.Fuzzy
	e.cfg.EnableTypoCorrection = p.TypoCorrection
	e.cfg.PreferCorrection = p.PreferCorrection
	e.cfg.EnableAssoc = p.Association
	e.cfg.EnableRerank = p.Rerank
	e.cfg.DisableAbbreviations = !p.Abbreviations
	e.cfg.DisableVMode = !p.VMode
	e.cfg.DisablePersonalization = !p.Personalize
}

// Keep exact matches, corrections and partial matches in their original
// groups. An explicit pin or learned choice must keep its position.
func preferLongPinyin(cands []Candidate) {
	for i := 0; i < len(cands); {
		first := cands[i]
		if first.Src == SourceUser || first.Src == SourceRaw {
			i++
			continue
		}
		end := i + 1
		for end < len(cands) {
			next := cands[end]
			if next.Full != first.Full || next.Aligned != first.Aligned ||
				next.correction != first.correction || next.Src == SourceUser || next.Src == SourceRaw {
				break
			}
			end++
		}
		slices.SortStableFunc(cands[i:end], func(a, b Candidate) int {
			if b.ConsumedChars != a.ConsumedChars {
				return b.ConsumedChars - a.ConsumedChars
			}
			return strings.Count(b.Pinyin, " ") - strings.Count(a.Pinyin, " ")
		})
		i = end
	}
	finalizePresentationScores(cands)
}

func (s *Session) learnLocked(prev, word string, syls []string) {
	if s.private {
		return
	}
	if p := s.prefs; p != nil {
		if !p.Learn || !p.LearnPhrases && len(s.committed) > 1 {
			return
		}
		if !p.LearnContext {
			prev = ""
		}
	}
	s.engine.UserDict().LearnWithContext(prev, word, syls)
}

var simplifiedToTraditional = sync.OnceValues(func() (*opencc.OpenCC, error) { return opencc.New("s2t") })
var traditionalToSimplified = sync.OnceValues(func() (*opencc.OpenCC, error) { return opencc.New("t2s") })

// Keep dictionary keys and learning in the original script. Convert only
// displayed text, commits and the context returned by the host.
func (s *Session) convertScript(text string, converter func() (*opencc.OpenCC, error)) string {
	if text == "" || !s.traditional {
		return text
	}
	if c, err := converter(); err == nil {
		if out, err := c.Convert(text); err == nil {
			return out
		}
	}
	return text
}

func (s *Session) display(text string) string {
	return s.convertScript(text, simplifiedToTraditional)
}
