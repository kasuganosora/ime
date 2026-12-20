//go:build linux

package main

import (
	"testing"

	ime "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ui/core"
	"github.com/kasuganosora/ui/event"
	"github.com/kasuganosora/ui/widget"
)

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
		if item.Label == "模糊音" {
			for _, c := range w.page.Children() {
				if sw, ok := c.(*widget.Switch); ok {
					click(sw.ElementID())
				}
			}
		}
	}
	want := ime.DefaultPreferences()
	want.PageSize, want.Vertical, want.Fuzzy = 5, true, false
	click(buttons["保存"])
	if got, err := ime.LoadPreferences(); err != nil || got != want {
		t.Fatalf("saved preferences: %+v, %v", got, err)
	}
	click(buttons["恢复默认"])
	click(tabs.Element().ChildIDs()[0])
	if w.page != general || w.p != ime.DefaultPreferences() {
		t.Fatal("reset did not restore the initial page values")
	}
	click(buttons["关闭"])
	if got, err := ime.LoadPreferences(); !closed || err != nil || got != want {
		t.Fatal("closing without saving changed the file")
	}
}
