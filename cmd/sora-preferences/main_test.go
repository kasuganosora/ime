//go:build linux

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	ime "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ui/core"
	"github.com/kasuganosora/ui/event"
	"github.com/kasuganosora/ui/render"
	"github.com/kasuganosora/ui/widget"
)

func buildTestSeedEngine() *ime.Engine {
	eng := ime.NewEngine(ime.DefaultConfig())
	d := eng.Dict()
	d.AddSysWord("你好", []string{"ni", "hao"}, 500, 0)
	d.AddSysWord("世界", []string{"shi", "jie"}, 520, 0)
	d.AddSysWord("春日", []string{"chun", "ri"}, 600, 0)
	d.AddSysWord("野", []string{"ye"}, 580, 0)
	d.AddSysWord("穹", []string{"qiong"}, 640, 0)
	d.AddSysWord("重庆", []string{"chong", "qing"}, 510, 0)
	d.AddSysWord("重", []string{"zhong"}, 490, 0)
	d.AddSysWord("火锅", []string{"huo", "guo"}, 540, 0)
	d.AddSysWord("西", []string{"xi"}, 500, 0)
	d.AddSysWord("安", []string{"an"}, 510, 0)
	d.AddSysWord("仙", []string{"xian"}, 550, 0)
	d.AddSysWord("恤", []string{"xu"}, 620, 0)
	d.AddSysWord("哆", []string{"duo"}, 610, 0)
	d.AddSysWord("啦", []string{"la"}, 540, 0)
	d.AddSysWord("梦", []string{"meng"}, 530, 0)
	d.AddSysWord("网络", []string{"wang", "luo"}, 520, 0)
	d.Finalize()
	return eng
}

func clickElement(t *testing.T, tree *core.Tree, id core.ElementID) {
	t.Helper()
	handlers := tree.Handlers(id, event.MouseClick)
	if len(handlers) == 0 {
		t.Fatalf("missing click handler for %d", id)
	}
	for _, h := range handlers {
		h(&event.Event{Type: event.MouseClick})
	}
}

// sendX11Key simulates kasuganosora/ui's Linux X11 event translation: KeyDown followed by
// KeyPress with unshifted rune (even when mods.Shift is true), then KeyUp.
func sendX11Key(tree *core.Tree, key event.Key, unshiftedChar rune, mods event.Modifiers) {
	tree.RouteKey(&event.Event{
		Type:      event.KeyDown,
		Key:       key,
		Modifiers: mods,
	})
	if unshiftedChar >= 32 && unshiftedChar != 127 {
		tree.RouteKey(&event.Event{
			Type:      event.KeyPress,
			Char:      unshiftedChar,
			Modifiers: mods,
		})
	}
	tree.RouteKey(&event.Event{
		Type:      event.KeyUp,
		Key:       key,
		Modifiers: mods,
	})
}

func TestResolveCJKFont(t *testing.T) {
	// Verify all required distro font locations are registered in systemCJKFontCandidates.
	for _, required := range []string{
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/google-noto-sans-cjk-fonts/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/google-noto-sans-cjk-vf-fonts/NotoSansCJK-VF.otf.ttc",
		"/usr/share/fonts/truetype/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/wqy-microhei-fonts/wqy-microhei.ttc",
	} {
		if !slices.Contains(systemCJKFontCandidates, required) {
			t.Fatalf("systemCJKFontCandidates missing distro font path %q", required)
		}
	}

	root := t.TempDir()
	fedoraFont := filepath.Join(root, "usr/share/fonts/google-noto-sans-cjk-fonts/NotoSansCJK-Regular.ttc")
	suseFont := filepath.Join(root, "usr/share/fonts/truetype/NotoSansCJK-Regular.ttc")
	dirNotFile := filepath.Join(root, "usr/share/fonts/dir-only")
	if err := os.MkdirAll(filepath.Dir(fedoraFont), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(suseFont), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirNotFile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fedoraFont, []byte("ttc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(suseFont, []byte("ttc"), 0o644); err != nil {
		t.Fatal(err)
	}

	fcCalled := false
	got := resolveCJKFontFrom(
		[]string{dirNotFile, filepath.Join(root, "missing.ttc"), fedoraFont, suseFont},
		func() string { fcCalled = true; return suseFont },
	)
	if got != fedoraFont || fcCalled {
		t.Fatalf("expected first existing regular file %q without calling fc-match, got %q (fcCalled=%v)", fedoraFont, got, fcCalled)
	}

	// Fallback to fc-match when no static path exists (e.g. NixOS or ~/.local/share/fonts).
	got = resolveCJKFontFrom(
		[]string{dirNotFile, filepath.Join(root, "missing.ttc")},
		func() string { return "  " + suseFont + "\n" },
	)
	if got != suseFont {
		t.Fatalf("expected fc-match fallback %q, got %q", suseFont, got)
	}

	// Graceful empty return when neither candidate nor fc-match exists.
	got = resolveCJKFontFrom(
		[]string{filepath.Join(root, "missing.ttc")},
		func() string { return filepath.Join(root, "also-missing.ttc") },
	)
	if got != "" {
		t.Fatalf("expected empty fallback when no font exists, got %q", got)
	}
}

// Exercise all 9 tabs, VMode toggle, user.dict read-only summary, and preference persistence.
func TestPreferencesWindow(t *testing.T) {
	cfgHome := t.TempDir()
	dataHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_DATA_HOME", dataHome)

	// Write a sample user.dict with one pinned word, one delta batch, and a torn trailing delta line.
	userDictPath := filepath.Join(dataHome, "imecore", "user.dict")
	if err := os.MkdirAll(filepath.Dir(userDictPath), 0o700); err != nil {
		t.Fatal(err)
	}
	sampleUserDict := "# imecore userdict v2\n" +
		"你好\tni hao\t3\t{\"used\":1700000000,\"weight\":3,\"pin\":true,\"seq\":1}\n" +
		"世界\tshi jie\t2\t{\"used\":1700000010,\"weight\":2,\"seq\":2}\n" +
		"#delta\t[{\"word\":\"春日\",\"py\":\"chun ri\",\"count\":1,\"used\":1700000020,\"weight\":1,\"seq\":3}]\n" +
		"#delta\t[{\"word\":\"torn\""
	if err := os.WriteFile(userDictPath, []byte(sampleUserDict), 0o600); err != nil {
		t.Fatal(err)
	}

	tree := core.NewTree()
	cfg := widget.DefaultConfig()
	root := widget.NewDiv(tree, cfg)
	tree.AppendChild(tree.Root(), root.ElementID())
	w := window{tree: tree, cfg: cfg, root: root, p: ime.DefaultPreferences()}
	defer w.destroy()
	closed := false
	w.build(func() { closed = true })
	w.composer.setEngine(buildTestSeedEngine(), true)
	w.layout(tree, root, width, height)

	var tabs *widget.Tabs
	buttons := map[string]core.ElementID{}
	for _, c := range root.Children() {
		switch x := c.(type) {
		case *widget.Tabs:
			tabs = x
		case *widget.Button:
			buttons[x.Label()] = x.ElementID()
		}
	}
	if tabs == nil || len(tabs.List()) != 9 {
		t.Fatalf("expected 9 tabs including 日语 and 用户词典, got %v", tabs)
	}
	general := w.page
	for _, c := range general.Children() {
		switch x := c.(type) {
		case *widget.Slider:
			x.SetValue(5)
		case *widget.Radio:
			if x.Label() == "垂直" {
				clickElement(t, tree, x.ElementID())
			}
		}
	}
	for i, item := range tabs.List() {
		clickElement(t, tree, tabs.Element().ChildIDs()[i])
		w.layout(tree, root, width, height)
		if tabs.Value() != item.Value || len(w.page.Children()) == 0 {
			t.Fatalf("failed to open %q", item.Label)
		}
		if item.Label == "拼音模式" {
			var switches []*widget.Switch
			for _, c := range w.page.Children() {
				if sw, ok := c.(*widget.Switch); ok {
					switches = append(switches, sw)
				}
			}
			if len(switches) != 4 || switches[2].IsDisabled() || !switches[3].Value() {
				t.Fatalf("expected 4 switches on 拼音模式 with VMode initially on, got %d", len(switches))
			}
			clickElement(t, tree, switches[1].ElementID()) // turn off TypoCorrection
			if !switches[2].IsDisabled() {
				t.Fatal("PreferCorrection should be disabled when TypoCorrection is off")
			}
			clickElement(t, tree, switches[1].ElementID()) // turn TypoCorrection back on
			if switches[2].IsDisabled() {
				t.Fatal("PreferCorrection should re-enable when TypoCorrection is on")
			}
			clickElement(t, tree, switches[3].ElementID()) // turn off VMode
		}
		if item.Label == "用户数据" {
			var switches []*widget.Switch
			for _, c := range w.page.Children() {
				if sw, ok := c.(*widget.Switch); ok {
					switches = append(switches, sw)
				}
			}
			if len(switches) != 3 {
				t.Fatalf("expected 3 learning switches, got %d", len(switches))
			}
			clickElement(t, tree, switches[0].ElementID()) // turn off Learn
			if !switches[1].IsDisabled() || !switches[2].IsDisabled() {
				t.Fatal("LearnPhrases and LearnContext should be disabled when Learn is off")
			}
			if !strings.Contains(w.userDictSummary.Text(), "已记录 3 条") || !strings.Contains(w.userDictSummary.Text(), "含 1 条置顶") {
				t.Fatalf("unexpected user.dict summary: %q", w.userDictSummary.Text())
			}
		}
		if item.Label == "模糊音" {
			for _, c := range w.page.Children() {
				if sw, ok := c.(*widget.Switch); ok {
					clickElement(t, tree, sw.ElementID())
				}
			}
		}
		if item.Label == "日语" {
			var switches []*widget.Switch
			var jaSlider *widget.Slider
			for _, c := range w.page.Children() {
				switch x := c.(type) {
				case *widget.Switch:
					switches = append(switches, x)
				case *widget.Slider:
					jaSlider = x
				}
			}
			if len(switches) != 1 || jaSlider == nil {
				t.Fatalf("Japanese tab controls: switches=%d slider=%v", len(switches), jaSlider)
			}
			clickElement(t, tree, switches[0].ElementID()) // show reading
			jaSlider.SetValue(3)
			if !w.p.JAShowReading || w.p.JAPageSize != 3 {
				t.Fatalf("Japanese controls did not update preferences: %+v", w.p)
			}
		}
	}
	want := ime.DefaultPreferences()
	want.PageSize, want.Vertical, want.Fuzzy, want.Learn, want.VMode = 5, true, false, false, false
	want.JAPageSize, want.JAShowReading = 3, true
	clickElement(t, tree, buttons["保存"])
	if w.status.Text() != "已保存并立即生效" {
		t.Fatalf("unexpected save status text: %q", w.status.Text())
	}
	if got, err := ime.LoadPreferences(); err != nil || got != want {
		t.Fatalf("saved preferences: %+v, %v (want %+v)", got, err, want)
	}
	clickElement(t, tree, buttons["恢复默认"])
	// Find 用户数据 tab index (index 5 in the 9-tab layout)
	clickElement(t, tree, tabs.Element().ChildIDs()[5])
	for _, c := range w.page.Children() {
		if sw, ok := c.(*widget.Switch); ok && sw.IsDisabled() {
			t.Fatal("reset did not re-enable dependent switches")
		}
	}
	clickElement(t, tree, tabs.Element().ChildIDs()[0])
	if w.page != general || w.p != ime.DefaultPreferences() {
		t.Fatal("reset did not restore the initial page values")
	}
	clickElement(t, tree, buttons["关闭"])
	if got, err := ime.LoadPreferences(); !closed || err != nil || got != want {
		t.Fatal("closing without saving changed the file")
	}
}

func TestCustomDictPinyinAndPersistence(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	eng := buildTestSeedEngine()
	defer eng.Close()
	d := eng.Dict()

	cases := []struct {
		word   string
		rawPy  string
		wantPy string
	}{
		{"春日野穹", "", "chun ri ye qiong"},
		{"重庆火锅", "", "chong qing huo guo"},
		{"T恤", "", "ti xu"},
		{"哆啦A梦", "", "duo la a meng"},
		{"5G网络", "", "wu ji wang luo"},
		{"bilibili", "", "bi li bi li"},
		{"春日野穹", "chunriyeqiong", "chun ri ye qiong"},
		{"西安", "xian", "xi an"},
		{"仙", "xian", "xian"},
		{"重庆", "chong2qing4", "chong qing"},
		{"略过", "lüè guò", "lve guo"},
		{"学习", "xve'xi", "xue xi"},
		{"OpenAI", "", "o pen ai"},
		{"OpenAI", "ou pen ei ai", "ou pen ei ai"},
		{"GitHub", "ji te ha bu", "ji te ha bu"},
	}
	for _, tc := range cases {
		got, err := ResolveCustomPinyin(tc.word, tc.rawPy, d)
		if err != nil || got != tc.wantPy {
			t.Fatalf("ResolveCustomPinyin(%q, %q) = (%q, %v), want %q", tc.word, tc.rawPy, got, err, tc.wantPy)
		}
	}

	if _, err := ResolveCustomPinyin("GitHub", "", d); err == nil {
		t.Fatal("expected pure non-pinyin English word GitHub with blank pinyin to request explicit trigger")
	}

	path, err := CustomDictPath()
	if err != nil {
		t.Fatal(err)
	}
	entries := []CustomDictEntry{
		{Word: "春日野穹", Pinyin: "chun ri ye qiong", Weight: CustomWeightTop},
		{Word: "重庆火锅", Pinyin: "chong qing huo guo", Weight: CustomWeightHigh},
		{Word: "雾凇拼音", Pinyin: "wu song pin yin", Weight: 0},
	}
	if err := SaveCustomDictEntries(path, entries); err != nil {
		t.Fatalf("SaveCustomDictEntries failed: %v", err)
	}
	loaded, err := LoadCustomDictEntries(path)
	if err != nil || !slices.Equal(loaded, entries) {
		t.Fatalf("LoadCustomDictEntries mismatch: got %+v (%v), want %+v", loaded, err, entries)
	}

	// Verify core's LoadCustomDictYAML reads our generated file cleanly and ranks custom words.
	verifyDict := ime.NewDict()
	n, err := ime.LoadCustomDictYAML(path, verifyDict)
	if err != nil || n != 3 {
		t.Fatalf("ime.LoadCustomDictYAML loaded (%d, %v), want (3, nil)", n, err)
	}
	hits := verifyDict.LookupExact([]string{"chun", "ri", "ye", "qiong"})
	if len(hits) == 0 || hits[0].Word != "春日野穹" {
		t.Fatalf("expected 春日野穹 in core Dict after YAML load, got %+v", hits)
	}

	// Verify filtering by Hanzi, spaced Pinyin, compact Pinyin, and initials.
	if got := FilterCustomDictEntries(entries, "cryq"); !slices.Equal(got, []int{0}) {
		t.Fatalf("initials filter cryq got %v, want [0]", got)
	}
	if got := FilterCustomDictEntries(entries, "chongqing"); !slices.Equal(got, []int{1}) {
		t.Fatalf("compact pinyin filter chongqing got %v, want [1]", got)
	}
	if got := FilterCustomDictEntries(entries, "雾凇"); !slices.Equal(got, []int{2}) {
		t.Fatalf("word filter 雾凇 got %v, want [2]", got)
	}
}

func TestX11InputShiftClipboardAndInlineComposerUI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tree := core.NewTree()
	cfg := widget.DefaultConfig()
	clip := &linuxClipboardPlatform{
		readFn:  func() (string, bool) { return "", false },
		writeFn: func(string) bool { return true },
	}
	cfg.Platform = clip
	root := widget.NewDiv(tree, cfg)
	tree.AppendChild(tree.Root(), root.ElementID())

	w := window{tree: tree, cfg: cfg, root: root, p: ime.DefaultPreferences()}
	defer w.destroy()
	w.build(func() {})
	w.composer.setEngine(buildTestSeedEngine(), true)
	w.layout(tree, root, width, height)

	// Switch to 用户词典 tab (index 4).
	var tabs *widget.Tabs
	for _, c := range root.Children() {
		if tb, ok := c.(*widget.Tabs); ok {
			tabs = tb
		}
	}
	clickElement(t, tree, tabs.Element().ChildIDs()[4])
	w.layout(tree, root, width, height)

	dt := w.dictTab
	tree.SetFocused(dt.wordInput.ElementID(), true)

	// 1. Inline imecore Pinyin typing: type "nihao" + Space -> commits "你好" into wordInput!
	for _, kv := range []struct {
		k event.Key
		c rune
	}{
		{event.KeyN, 'n'},
		{event.KeyI, 'i'},
		{event.KeyH, 'h'},
		{event.KeyA, 'a'},
		{event.KeyO, 'o'},
	} {
		sendX11Key(tree, kv.k, kv.c, event.Modifiers{})
	}
	if !w.composer.isComposing() || !strings.HasPrefix(dt.candBtns[0].Label(), "1.你好") {
		t.Fatalf("expected inline composer candidate 1.你好, composing=%v label=%q", w.composer.isComposing(), dt.candBtns[0].Label())
	}
	sendX11Key(tree, event.KeySpace, ' ', event.Modifiers{})
	if dt.wordInput.Value() != "你好" {
		t.Fatalf("expected Space to commit 你好 into wordInput, got %q", dt.wordInput.Value())
	}

	// 2. Type "shijie" and mouse-click candidate button 1 -> appends "世界"!
	for _, kv := range []struct {
		k event.Key
		c rune
	}{
		{event.KeyS, 's'},
		{event.KeyH, 'h'},
		{event.KeyI, 'i'},
		{event.KeyJ, 'j'},
		{event.KeyI, 'i'},
		{event.KeyE, 'e'},
	} {
		sendX11Key(tree, kv.k, kv.c, event.Modifiers{})
	}
	clickElement(t, tree, dt.candBtns[0].ElementID())
	if dt.wordInput.Value() != "你好世界" {
		t.Fatalf("expected candidate click to append 世界, got %q", dt.wordInput.Value())
	}

	// 3. Single Shift tap toggles inline composer to English direct mode, and X11 Shift+letter/symbol upgrades ASCII case!
	dt.wordInput.SetValue("")
	tree.SetFocused(dt.wordInput.ElementID(), true)
	sendX11Key(tree, event.KeyLeftShift, 0, event.Modifiers{})
	if w.composer.isChineseMode() {
		t.Fatal("expected single Shift tap to toggle inline composer into direct English mode")
	}
	// Simulate X11's unshifted KeyPress('o', Shift:true), KeyPress('-', Shift:true) -> "O_a"
	sendX11Key(tree, event.KeyO, 'o', event.Modifiers{Shift: true})
	sendX11Key(tree, event.KeyMinus, '-', event.Modifiers{Shift: true})
	sendX11Key(tree, event.KeyA, 'a', event.Modifiers{})
	if dt.wordInput.Value() != "O_a" {
		t.Fatalf("expected X11 Shift capture fix to produce O_a, got %q", dt.wordInput.Value())
	}

	// 4. Clipboard UTF-8 Chinese paste via Ctrl+V AND via [粘贴] button!
	dt.wordInput.SetValue("")
	clip.SetClipboardText("春日")
	sendX11Key(tree, event.KeyV, 'v', event.Modifiers{Ctrl: true})
	if dt.wordInput.Value() != "春日" {
		t.Fatalf("expected Ctrl+V to paste 春日, got %q", dt.wordInput.Value())
	}
	clip.SetClipboardText("野穹")
	clickElement(t, tree, dt.pasteBtn.ElementID())
	if dt.wordInput.Value() != "春日野穹" {
		t.Fatalf("expected 粘贴 button to append 野穹, got %q", dt.wordInput.Value())
	}
	if !strings.Contains(dt.hintLabel.Text(), "chun ri ye qiong") {
		t.Fatalf("expected live auto-pinyin preview chun ri ye qiong, got %q", dt.hintLabel.Text())
	}
}

func TestCustomDictTabCRUDAndPagination(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tree := core.NewTree()
	cfg := widget.DefaultConfig()
	root := widget.NewDiv(tree, cfg)
	tree.AppendChild(tree.Root(), root.ElementID())

	w := window{tree: tree, cfg: cfg, root: root, p: ime.DefaultPreferences()}
	defer w.destroy()
	w.build(func() {})
	w.composer.setEngine(buildTestSeedEngine(), true)
	w.layout(tree, root, width, height)

	var tabs *widget.Tabs
	buttons := map[string]core.ElementID{}
	for _, c := range root.Children() {
		switch x := c.(type) {
		case *widget.Tabs:
			tabs = x
		case *widget.Button:
			buttons[x.Label()] = x.ElementID()
		}
	}
	clickElement(t, tree, tabs.Element().ChildIDs()[4]) // 用户词典
	w.layout(tree, root, width, height)
	dt := w.dictTab

	// 1. Add "春日野穹" with blank Pinyin and cycled Top priority ("置顶").
	insertTextIntoInput(tree, dt.wordInput, "春日野穹")
	clickElement(t, tree, dt.weightBtn.ElementID()) // 优先 (500000) -> 置顶 (5000000)
	if !strings.Contains(dt.weightBtn.Label(), "置顶") {
		t.Fatalf("expected weight button to cycle to 置顶, got %q", dt.weightBtn.Label())
	}
	clickElement(t, tree, dt.submitBtn.ElementID())
	if len(dt.entries) != 1 || dt.entries[0].Pinyin != "chun ri ye qiong" || dt.entries[0].Weight != CustomWeightTop {
		t.Fatalf("unexpected added entry: %+v", dt.entries)
	}

	// 2. Add "西安" with unspaced "xian" + 7 more entries (9 total -> 2 pages of 7 + 2).
	dt.wordInput.SetValue("西安")
	dt.pinyinInput.SetValue("xian")
	clickElement(t, tree, dt.submitBtn.ElementID())
	if dt.entries[0].Word != "西安" || dt.entries[0].Pinyin != "xi an" {
		t.Fatalf("expected unspaced xian for 西安 to segment to 'xi an', got %+v", dt.entries[0])
	}

	for i := 1; i <= 7; i++ {
		dt.wordInput.SetValue("词条" + strconv.Itoa(i))
		dt.pinyinInput.SetValue("ci tiao")
		clickElement(t, tree, dt.submitBtn.ElementID())
	}
	if len(dt.entries) != 9 || dt.pageLabel.Text() != "第 1 / 2 页" {
		t.Fatalf("expected 9 entries across 2 pages, got count=%d page=%q", len(dt.entries), dt.pageLabel.Text())
	}
	clickElement(t, tree, dt.nextPageBtn.ElementID())
	if dt.pageLabel.Text() != "第 2 / 2 页" {
		t.Fatalf("expected page 2, got %q", dt.pageLabel.Text())
	}
	clickElement(t, tree, dt.prevPageBtn.ElementID())
	if dt.pageLabel.Text() != "第 1 / 2 页" {
		t.Fatalf("expected page 1, got %q", dt.pageLabel.Text())
	}

	// 3. Filter by initials "cryq", edit "春日野穹" pinyin & save update.
	insertTextIntoInput(tree, dt.searchInput, "cryq")
	if len(dt.filtered) != 1 || dt.rows[0].wordLbl.Text() != "春日野穹" {
		t.Fatalf("expected cryq search to match 春日野穹, filtered=%v row0=%q", dt.filtered, dt.rows[0].wordLbl.Text())
	}
	clickElement(t, tree, dt.rows[0].editBtn.ElementID())
	if dt.submitBtn.Label() != "更新" || dt.wordInput.Value() != "春日野穹" {
		t.Fatalf("expected edit mode for 春日野穹, submitLabel=%q word=%q", dt.submitBtn.Label(), dt.wordInput.Value())
	}
	dt.pinyinInput.SetValue("chun ri ye qiong")
	clickElement(t, tree, dt.weightBtn.ElementID()) // 置顶 -> 普通
	clickElement(t, tree, dt.submitBtn.ElementID())

	// Clear search and verify disk round-trip.
	dt.searchInput.SetValue("")
	dt.refreshList()

	// Delete top row ("词条7") and verify 8 entries remain on disk.
	clickElement(t, tree, dt.rows[0].delBtn.ElementID())
	path, _ := CustomDictPath()
	saved, err := LoadCustomDictEntries(path)
	if err != nil || len(saved) != 8 {
		t.Fatalf("expected 8 saved entries after delete, got %d (%v)", len(saved), err)
	}

	// 4. Verify "恢复默认" resets Preferences without deleting custom.dict.yaml entries!
	clickElement(t, tree, buttons["恢复默认"])
	afterReset, err := LoadCustomDictEntries(path)
	if err != nil || len(afterReset) != 8 {
		t.Fatalf("恢复默认 must preserve custom.dict.yaml, got %d (%v)", len(afterReset), err)
	}
}

func TestPreferencesWindowHeadlessDrawAndComposerEdgeCases(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tree := core.NewTree()
	cfg := widget.DefaultConfig()
	root := widget.NewDiv(tree, cfg)
	tree.AppendChild(tree.Root(), root.ElementID())

	w := window{tree: tree, cfg: cfg, root: root, p: ime.DefaultPreferences()}
	defer w.destroy()
	w.build(func() {})
	w.composer.setEngine(buildTestSeedEngine(), true)
	w.layout(tree, root, width, height)

	buf := render.NewCommandBuffer()
	var tabs *widget.Tabs
	buttons := map[string]core.ElementID{}
	for _, c := range root.Children() {
		switch x := c.(type) {
		case *widget.Tabs:
			tabs = x
		case *widget.Button:
			buttons[x.Label()] = x.ElementID()
		}
	}

	// Render every tab cleanly into a CommandBuffer.
	for i := range tabs.List() {
		clickElement(t, tree, tabs.Element().ChildIDs()[i])
		w.layout(tree, root, width, height)
		buf.Reset()
		root.Draw(buf)
		if buf.Len() == 0 {
			t.Fatalf("expected non-empty Draw command buffer on tab %d", i)
		}
	}

	// Open 用户词典 tab and exercise Backspace, Escape, Enter raw commit, and bottom Save draft flush.
	clickElement(t, tree, tabs.Element().ChildIDs()[4])
	w.layout(tree, root, width, height)
	dt := w.dictTab
	tree.SetFocused(dt.wordInput.ElementID(), true)

	// Type "ni", Backspace -> "n", Escape -> clears preedit without modifying wordInput.
	sendX11Key(tree, event.KeyN, 'n', event.Modifiers{})
	sendX11Key(tree, event.KeyI, 'i', event.Modifiers{})
	buf.Reset()
	root.Draw(buf) // Draw active inline candidate bar
	sendX11Key(tree, event.KeyBackspace, 0, event.Modifiers{})
	if st := w.composer.state(); st.RawKeys != "n" {
		t.Fatalf("expected Backspace in preedit to leave 'n', got %q", st.RawKeys)
	}
	sendX11Key(tree, event.KeyEscape, 0, event.Modifiers{})
	if w.composer.isComposing() || dt.wordInput.Value() != "" {
		t.Fatalf("expected Escape to clear preedit cleanly, composing=%v val=%q", w.composer.isComposing(), dt.wordInput.Value())
	}

	// Type "openai" while in Chinese mode and press Enter -> commits raw ASCII "openai",
	// then click bottom "保存" button -> flushes pending draft into custom.dict.yaml ("o pen ai")!
	for _, kv := range []struct {
		k event.Key
		c rune
	}{
		{event.KeyO, 'o'},
		{event.KeyP, 'p'},
		{event.KeyE, 'e'},
		{event.KeyN, 'n'},
		{event.KeyA, 'a'},
		{event.KeyI, 'i'},
	} {
		sendX11Key(tree, kv.k, kv.c, event.Modifiers{})
	}
	sendX11Key(tree, event.KeyEnter, 0, event.Modifiers{})
	if w.composer.isComposing() || dt.wordInput.Value() != "openai" {
		t.Fatalf("expected Enter during composition to commit raw 'openai', got %q", dt.wordInput.Value())
	}

	clickElement(t, tree, buttons["保存"])
	path, _ := CustomDictPath()
	saved, err := LoadCustomDictEntries(path)
	if err != nil || len(saved) != 1 || saved[0].Word != "openai" || saved[0].Pinyin != "o pen ai" {
		t.Fatalf("expected bottom Save button to flush pending draft, got %+v (%v)", saved, err)
	}
}
