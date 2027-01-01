//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ime "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ime/core/assocprofile"
	"github.com/kasuganosora/ui/core"
	"github.com/kasuganosora/ui/event"
	"github.com/kasuganosora/ui/widget"
)

const inlineCandPageSize = 6

func dataDirHasDict(dir string) bool {
	if dir == "" {
		return false
	}
	return isRegularFile(filepath.Join(dir, "imecore_dict.bin"))
}

func resolveLocalIMEDataDir() string {
	if env := strings.TrimSpace(os.Getenv("IMECORE_DATA_DIR")); dataDirHasDict(env) {
		return env
	}
	for _, sysDir := range []string{"/usr/share/imecore", "/usr/local/share/imecore"} {
		if dataDirHasDict(sysDir) {
			return sysDir
		}
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		if d := filepath.Join(xdg, "imecore"); dataDirHasDict(d) {
			return d
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if d := filepath.Join(home, ".local", "share", "imecore"); dataDirHasDict(d) {
			return d
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		for _, rel := range []string{"../share/imecore", "dicts", "../dicts", "../../dicts"} {
			if d := filepath.Clean(filepath.Join(exeDir, rel)); dataDirHasDict(d) {
				return d
			}
		}
	}
	for _, rel := range []string{"dicts", "../dicts", "../../dicts"} {
		if d, err := filepath.Abs(rel); err == nil && dataDirHasDict(d) {
			return d
		}
	}
	return ""
}

// insertTextIntoInput dispatches target-phase KeyPress events directly to inp so widget.Input
// replaces any active selection, inserts UTF-8 runes at CursorPos(), advances CursorPos(), and fires OnChange.
func insertTextIntoInput(tree *core.Tree, inp *widget.Input, text string) {
	if tree == nil || inp == nil || text == "" {
		return
	}
	disp := core.NewDispatcher(tree)
	for _, r := range text {
		if r == '\r' || r == '\n' || r == 0 {
			continue
		}
		disp.DispatchToTarget(inp.ElementID(), &event.Event{
			Type: event.KeyPress,
			Char: r,
		})
	}
}

// inlineComposer provides built-in imecore Pinyin-to-Chinese composition directly inside
// sora-preferences so users can enter Chinese words on any X11/XWayland desktop without XIM.
type inlineComposer struct {
	tree *core.Tree

	mu          sync.Mutex
	engine      *ime.Engine
	ownsEngine  bool
	loadTried   bool
	sess        *ime.Session
	chineseMode bool

	targets         map[core.ElementID]*widget.Input
	activeInput     *widget.Input
	eatNextKeyPress bool
	pendingShift    event.Key
	pendingShiftAt  time.Time

	onRefresh func()
}

func newInlineComposer(tree *core.Tree) *inlineComposer {
	return &inlineComposer{
		tree:        tree,
		chineseMode: true,
		targets:     make(map[core.ElementID]*widget.Input),
	}
}

func (c *inlineComposer) destroy() {
	if c == nil {
		return
	}
	c.mu.Lock()
	eng := c.engine
	owns := c.ownsEngine
	c.engine = nil
	c.sess = nil
	c.ownsEngine = false
	c.mu.Unlock()
	if owns && eng != nil {
		_ = eng.Close()
	}
}

func (c *inlineComposer) setEngine(eng *ime.Engine, takeOwnership bool) {
	c.mu.Lock()
	oldEng := c.engine
	oldOwns := c.ownsEngine
	c.engine = eng
	c.ownsEngine = takeOwnership
	c.loadTried = true
	if eng != nil {
		s := eng.NewSession()
		s.SetPrivate(true)
		s.SetPageSize(inlineCandPageSize)
		c.sess = s
	} else {
		c.sess = nil
	}
	c.mu.Unlock()
	if oldOwns && oldEng != nil && oldEng != eng {
		_ = oldEng.Close()
	}
	c.notifyRefresh()
}

func (c *inlineComposer) ensureEngine() *ime.Engine {
	c.mu.Lock()
	if c.engine != nil || c.loadTried {
		eng := c.engine
		c.mu.Unlock()
		return eng
	}
	c.loadTried = true
	c.mu.Unlock()

	dir := resolveLocalIMEDataDir()
	if dir == "" {
		return nil
	}
	cfg := ime.DefaultConfig()
	cfg.PageSize = inlineCandPageSize
	eng := ime.NewEngine(cfg)
	if n, err := assocprofile.LoadDataDir(eng, dir); err != nil || n == 0 {
		_ = eng.Close()
		return nil
	}
	s := eng.NewSession()
	s.SetPrivate(true)
	s.SetPageSize(inlineCandPageSize)

	c.mu.Lock()
	if c.engine == nil {
		c.engine = eng
		c.ownsEngine = true
		c.sess = s
	} else {
		existing := c.engine
		c.mu.Unlock()
		_ = eng.Close()
		return existing
	}
	c.mu.Unlock()
	return eng
}

func (c *inlineComposer) dict() *ime.Dict {
	eng := c.ensureEngine()
	if eng == nil {
		return nil
	}
	return eng.Dict()
}

func (c *inlineComposer) session() *ime.Session {
	_ = c.ensureEngine()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

func (c *inlineComposer) bindInput(inp *widget.Input) {
	if c == nil || inp == nil {
		return
	}
	c.targets[inp.ElementID()] = inp
	if c.activeInput == nil {
		c.activeInput = inp
	}
}

func (c *inlineComposer) switchTarget(inp *widget.Input) {
	if c == nil || inp == nil {
		return
	}
	if c.activeInput != inp {
		if s := c.sessionLocked(); s != nil {
			s.Reset()
		}
		c.activeInput = inp
		c.notifyRefresh()
	}
}

func (c *inlineComposer) sessionLocked() *ime.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

func (c *inlineComposer) reset() {
	if c == nil {
		return
	}
	c.eatNextKeyPress = false
	c.pendingShift = event.KeyUnknown
	if s := c.sessionLocked(); s != nil {
		s.Reset()
	}
	c.notifyRefresh()
}

func (c *inlineComposer) isChineseMode() bool {
	return c != nil && c.chineseMode
}

func (c *inlineComposer) toggleMode() {
	if c == nil {
		return
	}
	if c.chineseMode {
		c.commitRawToActive()
	}
	c.chineseMode = !c.chineseMode
	if !c.chineseMode {
		if s := c.sessionLocked(); s != nil {
			s.Reset()
		}
	}
	if c.activeInput != nil && c.tree != nil {
		c.tree.SetFocused(c.activeInput.ElementID(), true)
	}
	c.notifyRefresh()
}

func (c *inlineComposer) state() ime.SessionState {
	s := c.sessionLocked()
	if s == nil {
		return ime.SessionState{}
	}
	st := s.State()
	if st.Associating {
		return ime.SessionState{}
	}
	return st
}

func (c *inlineComposer) isComposing() bool {
	st := c.state()
	return st.Composing && !st.Associating
}

func (c *inlineComposer) commitRawToActive() {
	s := c.sessionLocked()
	if s == nil {
		return
	}
	st := s.State()
	if st.Composing && !st.Associating {
		raw := s.CommitRaw()
		s.Reset()
		if raw != "" && c.activeInput != nil {
			insertTextIntoInput(c.tree, c.activeInput, raw)
		}
	} else {
		s.Reset()
	}
	c.notifyRefresh()
}

func (c *inlineComposer) selectCandidateOnPage(pageIdx int) bool {
	s := c.session()
	if s == nil {
		return false
	}
	st := s.State()
	if !st.Composing || st.Associating || pageIdx < 0 || pageIdx >= len(st.Candidates) {
		return false
	}
	res := s.SelectOnPage(pageIdx)
	if !res.Handled {
		return false
	}
	if res.Done {
		s.Reset()
		if res.Committed != "" && c.activeInput != nil {
			insertTextIntoInput(c.tree, c.activeInput, res.Committed)
		}
	}
	if c.activeInput != nil && c.tree != nil {
		c.tree.SetFocused(c.activeInput.ElementID(), true)
	}
	c.notifyRefresh()
	return true
}

func (c *inlineComposer) pagePrev() {
	if s := c.sessionLocked(); s != nil && s.PagePrev() {
		if c.activeInput != nil && c.tree != nil {
			c.tree.SetFocused(c.activeInput.ElementID(), true)
		}
		c.notifyRefresh()
	}
}

func (c *inlineComposer) pageNext() {
	if s := c.sessionLocked(); s != nil && s.PageNext() {
		if c.activeInput != nil && c.tree != nil {
			c.tree.SetFocused(c.activeInput.ElementID(), true)
		}
		c.notifyRefresh()
	}
}

func (c *inlineComposer) focusedTarget() (*widget.Input, bool) {
	if c == nil || c.tree == nil {
		return nil, false
	}
	inp, ok := c.targets[c.tree.Focused()]
	if ok && inp != nil {
		c.activeInput = inp
		return inp, true
	}
	return nil, false
}

func (c *inlineComposer) notifyRefresh() {
	if c != nil && c.onRefresh != nil {
		c.onRefresh()
	}
}

func (c *inlineComposer) installCaptureHandlers(rootID core.ElementID) {
	c.tree.AddHandler(rootID, event.KeyDown, func(e *event.Event) {
		if e.Phase != event.PhaseCapture {
			return
		}
		inp, ok := c.focusedTarget()
		if !ok {
			c.pendingShift = event.KeyUnknown
			return
		}

		// Shift tap detection (<= 800ms) & Ctrl+Space mode switch.
		if e.Key == event.KeyLeftShift || e.Key == event.KeyRightShift {
			if !e.Modifiers.Ctrl && !e.Modifiers.Alt && !e.Modifiers.Super {
				c.pendingShift = e.Key
				c.pendingShiftAt = time.Now()
			} else {
				c.pendingShift = event.KeyUnknown
			}
			return
		}
		c.pendingShift = event.KeyUnknown

		if e.Modifiers.Ctrl && !e.Modifiers.Shift && !e.Modifiers.Alt && e.Key == event.KeySpace {
			c.eatNextKeyPress = true
			c.toggleMode()
			e.StopPropagation()
			return
		}

		if e.Modifiers.Ctrl || e.Modifiers.Alt || e.Modifiers.Super {
			// Let Ctrl+V / Ctrl+C / Ctrl+A / Ctrl+X pass straight to widget.Input.
			if e.Modifiers.Ctrl && e.Key == event.KeyV && c.isComposing() {
				c.reset()
			}
			return
		}

		if !c.chineseMode {
			return
		}

		sess := c.session()
		if sess == nil {
			return
		}
		st := sess.State()
		composing := st.Composing && !st.Associating

		// Lowercase a-z starts or continues Pinyin composition.
		if !e.Modifiers.Shift && e.Key >= event.KeyA && e.Key <= event.KeyZ {
			ch := byte('a' + (e.Key - event.KeyA))
			if sess.PushKey(ch) {
				c.eatNextKeyPress = true
				c.notifyRefresh()
				e.StopPropagation()
				return
			}
		}

		if !composing {
			return
		}

		// Keys handled only while actively composing Pinyin/v-mode.
		if !e.Modifiers.Shift && e.Key == event.KeyApostrophe {
			if sess.PushKey('\'') {
				c.eatNextKeyPress = true
				c.notifyRefresh()
				e.StopPropagation()
				return
			}
		}
		if e.Modifiers.Shift && e.Key == event.KeySlash && strings.HasPrefix(st.RawKeys, "v") {
			if sess.PushKey('?') {
				c.eatNextKeyPress = true
				c.notifyRefresh()
				e.StopPropagation()
				return
			}
		}

		switch e.Key {
		case event.KeySpace:
			idx := st.Highlighted
			if idx < 0 || idx >= len(st.Candidates) {
				idx = 0
			}
			c.eatNextKeyPress = true
			_ = c.selectCandidateOnPage(idx)
			e.StopPropagation()
		case event.Key1, event.Key2, event.Key3, event.Key4, event.Key5, event.Key6:
			if !e.Modifiers.Shift {
				idx := int(e.Key - event.Key1)
				c.eatNextKeyPress = true
				if idx < len(st.Candidates) {
					_ = c.selectCandidateOnPage(idx)
				}
				e.StopPropagation()
			}
		case event.Key7, event.Key8, event.Key9, event.Key0:
			if !e.Modifiers.Shift {
				c.eatNextKeyPress = true
				e.StopPropagation()
			}
		case event.KeyMinus, event.KeyPageUp:
			if !e.Modifiers.Shift {
				c.eatNextKeyPress = true
				c.pagePrev()
				e.StopPropagation()
			}
		case event.KeyEqual, event.KeyPageDown:
			if !e.Modifiers.Shift {
				c.eatNextKeyPress = true
				c.pageNext()
				e.StopPropagation()
			}
		case event.KeyBackspace:
			_ = sess.Backspace()
			if next := sess.State(); !next.Composing || next.Associating {
				sess.Reset()
			}
			c.notifyRefresh()
			e.StopPropagation()
		case event.KeyEscape:
			sess.Reset()
			c.notifyRefresh()
			e.StopPropagation()
		case event.KeyEnter:
			raw := sess.CommitRaw()
			sess.Reset()
			if raw != "" {
				insertTextIntoInput(c.tree, inp, raw)
			}
			c.notifyRefresh()
			e.StopPropagation()
		}
	})

	c.tree.AddHandler(rootID, event.KeyUp, func(e *event.Event) {
		if e.Phase != event.PhaseCapture {
			return
		}
		if (e.Key == event.KeyLeftShift || e.Key == event.KeyRightShift) &&
			e.Key == c.pendingShift &&
			time.Since(c.pendingShiftAt) <= 800*time.Millisecond {
			c.pendingShift = event.KeyUnknown
			if _, ok := c.focusedTarget(); ok {
				c.toggleMode()
				e.StopPropagation()
			}
			return
		}
		c.pendingShift = event.KeyUnknown
	})

	c.tree.AddHandler(rootID, event.KeyPress, func(e *event.Event) {
		if e.Phase != event.PhaseCapture {
			return
		}
		if c.eatNextKeyPress {
			c.eatNextKeyPress = false
			e.StopPropagation()
		}
	})
}

func formatInlineCandidateLabel(idx int, cand ime.Candidate) string {
	disp := cand.DisplayWord()
	if cand.ReadingAnnotation != "" {
		return fmt.Sprintf("%d.%s", idx+1, disp)
	}
	runes := []rune(disp)
	if len(runes) > 4 {
		disp = string(runes[:4]) + "…"
	}
	return fmt.Sprintf("%d.%s", idx+1, disp)
}
