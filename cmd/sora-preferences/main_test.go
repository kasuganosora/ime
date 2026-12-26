//go:build linux

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	ime "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ui/core"
	"github.com/kasuganosora/ui/event"
	"github.com/kasuganosora/ui/widget"
)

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

// Exercise the actual widget callbacks without requiring a display server.
func TestPreferencesWindow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tree := core.NewTree()
	cfg := widget.DefaultConfig()
	root := widget.NewDiv(tree, cfg)
	tree.AppendChild(tree.Root(), root.ElementID())
	w := window{tree: tree, cfg: cfg, root: root, p: ime.DefaultPreferences()}
	closed := false
	w.build(func() { closed = true })
	w.layout(tree, root, width, height)

	click := func(id core.ElementID) {
		t.Helper()
		handlers := tree.Handlers(id, event.MouseClick)
		if len(handlers) == 0 {
			t.Fatalf("missing click handler for %d", id)
		}
		for _, h := range handlers {
			h(&event.Event{Type: event.MouseClick})
		}
	}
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
	if tabs == nil || len(tabs.List()) != 7 {
		t.Fatal("incomplete tab bar")
	}
	general := w.page
	for _, c := range general.Children() {
		switch x := c.(type) {
		case *widget.Slider:
			x.SetValue(5)
		case *widget.Radio:
			if x.Label() == "垂直" {
				click(x.ElementID())
			}
		}
	}
	for i, item := range tabs.List() {
		click(tabs.Element().ChildIDs()[i])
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
			if len(switches) != 3 || switches[2].IsDisabled() {
				t.Fatalf("expected 3 switches with PreferCorrection initially enabled, got %d", len(switches))
			}
			click(switches[1].ElementID()) // turn off TypoCorrection
			if !switches[2].IsDisabled() {
				t.Fatal("PreferCorrection should be disabled when TypoCorrection is off")
			}
			click(switches[1].ElementID()) // turn TypoCorrection back on
			if switches[2].IsDisabled() {
				t.Fatal("PreferCorrection should re-enable when TypoCorrection is on")
			}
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
			click(switches[0].ElementID()) // turn off Learn
			if !switches[1].IsDisabled() || !switches[2].IsDisabled() {
				t.Fatal("LearnPhrases and LearnContext should be disabled when Learn is off")
			}
		}
		if item.Label == "模糊音" {
			for _, c := range w.page.Children() {
				if sw, ok := c.(*widget.Switch); ok {
					click(sw.ElementID())
				}
			}
		}
	}
	want := ime.DefaultPreferences()
	want.PageSize, want.Vertical, want.Fuzzy, want.Learn = 5, true, false, false
	click(buttons["保存"])
	if w.status.Text() != "已保存并立即生效" {
		t.Fatalf("unexpected save status text: %q", w.status.Text())
	}
	if got, err := ime.LoadPreferences(); err != nil || got != want {
		t.Fatalf("saved preferences: %+v, %v", got, err)
	}
	click(buttons["恢复默认"])
	click(tabs.Element().ChildIDs()[4]) // 用户数据
	for _, c := range w.page.Children() {
		if sw, ok := c.(*widget.Switch); ok && sw.IsDisabled() {
			t.Fatal("reset did not re-enable dependent switches")
		}
	}
	click(tabs.Element().ChildIDs()[0])
	if w.page != general || w.p != ime.DefaultPreferences() {
		t.Fatal("reset did not restore the initial page values")
	}
	click(buttons["关闭"])
	if got, err := ime.LoadPreferences(); !closed || err != nil || got != want {
		t.Fatal("closing without saving changed the file")
	}
}
