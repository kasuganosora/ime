//go:build linux

package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/kasuganosora/ui/core"
	"github.com/kasuganosora/ui/event"
	"github.com/kasuganosora/ui/platform"
)

// PureGo X11 bindings for zero-dependency ICCCM CLIPBOARD UTF8_STRING retrieval
// on an isolated helper Display* connection (never touches ui's main Display* queue).
var (
	x11ClipOnce              sync.Once
	x11ClipReady             bool
	fnClipXOpenDisplay       uintptr
	fnClipXCloseDisplay      uintptr
	fnClipXDefaultRootWindow uintptr
	fnClipXCreateSimpleWin   uintptr
	fnClipXDestroyWindow     uintptr
	fnClipXInternAtom        uintptr
	fnClipXGetSelectionOwner uintptr
	fnClipXConvertSelection  uintptr
	fnClipXPending           uintptr
	fnClipXNextEvent         uintptr
	fnClipXFlush             uintptr
	fnClipXGetWindowProperty uintptr
	fnClipXFree              uintptr
)

const (
	x11SelectionNotify = 31
	x11AtomString      = 31
)

type x11RawEvent [24]uint64

func initX11ClipboardSymbols() {
	x11ClipOnce.Do(func() {
		h, err := purego.Dlopen("libX11.so.6", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		sym := func(name string) uintptr {
			s, _ := purego.Dlsym(h, name)
			return s
		}
		fnClipXOpenDisplay = sym("XOpenDisplay")
		fnClipXCloseDisplay = sym("XCloseDisplay")
		fnClipXDefaultRootWindow = sym("XDefaultRootWindow")
		fnClipXCreateSimpleWin = sym("XCreateSimpleWindow")
		fnClipXDestroyWindow = sym("XDestroyWindow")
		fnClipXInternAtom = sym("XInternAtom")
		fnClipXGetSelectionOwner = sym("XGetSelectionOwner")
		fnClipXConvertSelection = sym("XConvertSelection")
		fnClipXPending = sym("XPending")
		fnClipXNextEvent = sym("XNextEvent")
		fnClipXFlush = sym("XFlush")
		fnClipXGetWindowProperty = sym("XGetWindowProperty")
		fnClipXFree = sym("XFree")

		x11ClipReady = fnClipXOpenDisplay != 0 &&
			fnClipXCloseDisplay != 0 &&
			fnClipXDefaultRootWindow != 0 &&
			fnClipXCreateSimpleWin != 0 &&
			fnClipXDestroyWindow != 0 &&
			fnClipXInternAtom != 0 &&
			fnClipXGetSelectionOwner != 0 &&
			fnClipXConvertSelection != 0 &&
			fnClipXPending != 0 &&
			fnClipXNextEvent != 0 &&
			fnClipXFlush != 0 &&
			fnClipXGetWindowProperty != 0 &&
			fnClipXFree != 0
	})
}

func x11InternAtom(dpy uintptr, name string) uint64 {
	b := make([]byte, len(name)+1)
	copy(b, name)
	r, _, _ := purego.SyscallN(fnClipXInternAtom, dpy, uintptr(unsafe.Pointer(&b[0])), 0)
	return uint64(r)
}

func readX11ClipboardSelection(selectionName string) (string, bool) {
	if os.Getenv("DISPLAY") == "" {
		return "", false
	}
	initX11ClipboardSymbols()
	if !x11ClipReady {
		return "", false
	}
	dpy, _, _ := purego.SyscallN(fnClipXOpenDisplay, 0)
	if dpy == 0 {
		return "", false
	}
	defer purego.SyscallN(fnClipXCloseDisplay, dpy)

	selAtom := x11InternAtom(dpy, selectionName)
	if selAtom == 0 {
		return "", false
	}
	owner, _, _ := purego.SyscallN(fnClipXGetSelectionOwner, dpy, uintptr(selAtom))
	if owner == 0 {
		return "", false
	}

	root, _, _ := purego.SyscallN(fnClipXDefaultRootWindow, dpy)
	reqWin, _, _ := purego.SyscallN(fnClipXCreateSimpleWin, dpy, root, 0, 0, 1, 1, 0, 0, 0)
	if reqWin == 0 {
		return "", false
	}
	defer purego.SyscallN(fnClipXDestroyWindow, dpy, reqWin)

	utf8Atom := x11InternAtom(dpy, "UTF8_STRING")
	incrAtom := x11InternAtom(dpy, "INCR")
	propAtom := x11InternAtom(dpy, "_SORA_CLIPBOARD_PROP")

	for _, targetAtom := range []uint64{utf8Atom, x11AtomString} {
		if targetAtom == 0 {
			continue
		}
		purego.SyscallN(fnClipXConvertSelection, dpy, uintptr(selAtom), uintptr(targetAtom), uintptr(propAtom), reqWin, 0)
		purego.SyscallN(fnClipXFlush, dpy)

		deadline := time.Now().Add(40 * time.Millisecond)
		converted := false
		rejected := false
		for time.Now().Before(deadline) {
			pending, _, _ := purego.SyscallN(fnClipXPending, dpy)
			if int(pending) <= 0 {
				time.Sleep(time.Millisecond)
				continue
			}
			var xe x11RawEvent
			purego.SyscallN(fnClipXNextEvent, dpy, uintptr(unsafe.Pointer(&xe)))
			if int32(xe[0]) == x11SelectionNotify {
				// XSelectionEvent on 64-bit Linux stores property Atom at index 7.
				if xe[7] == 0 {
					rejected = true
				} else {
					converted = true
				}
				break
			}
		}
		if rejected || !converted {
			continue
		}

		var (
			actualType   uint64
			actualFormat int32
			nItems       uint64
			bytesAfter   uint64
			propData     *byte
		)
		rc, _, _ := purego.SyscallN(
			fnClipXGetWindowProperty,
			dpy,
			reqWin,
			uintptr(propAtom),
			0,
			1<<18, // up to 1 MiB (4-byte units)
			1,     // delete = True
			0,     // AnyPropertyType
			uintptr(unsafe.Pointer(&actualType)),
			uintptr(unsafe.Pointer(&actualFormat)),
			uintptr(unsafe.Pointer(&nItems)),
			uintptr(unsafe.Pointer(&bytesAfter)),
			uintptr(unsafe.Pointer(&propData)),
		)
		if propData != nil {
			defer purego.SyscallN(fnClipXFree, uintptr(unsafe.Pointer(propData)))
		}
		if int32(rc) != 0 || actualType == incrAtom {
			return "", false
		}
		if actualFormat == 8 && nItems > 0 && propData != nil {
			raw := unsafe.Slice(propData, int(nItems))
			return string(raw), true
		}
	}
	return "", false
}

func readCLIClipboard() (string, bool) {
	type cmdSpec struct {
		bin  string
		args []string
	}
	var candidates []cmdSpec
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		candidates = append(candidates, cmdSpec{"wl-paste", []string{"--no-newline"}})
	}
	if os.Getenv("DISPLAY") != "" {
		candidates = append(candidates,
			cmdSpec{"xclip", []string{"-selection", "clipboard", "-o"}},
			cmdSpec{"xsel", []string{"--clipboard", "--output"}},
		)
	}
	for _, c := range candidates {
		path, err := exec.LookPath(c.bin)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		out, runErr := exec.CommandContext(ctx, path, c.args...).Output()
		cancel()
		if runErr == nil {
			return string(out), true
		}
	}
	return "", false
}

func writeCLIClipboard(text string) bool {
	type cmdSpec struct {
		bin  string
		args []string
	}
	var candidates []cmdSpec
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		candidates = append(candidates, cmdSpec{"wl-copy", nil})
	}
	if os.Getenv("DISPLAY") != "" {
		candidates = append(candidates,
			cmdSpec{"xclip", []string{"-selection", "clipboard", "-i"}},
			cmdSpec{"xsel", []string{"--clipboard", "--input"}},
		)
	}
	for _, c := range candidates {
		path, err := exec.LookPath(c.bin)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		cmd := exec.CommandContext(ctx, path, c.args...)
		cmd.Stdin = strings.NewReader(text)
		// Leave Stdout/Stderr nil so daemonized selection owners like xclip -i do not hold pipes open.
		err = cmd.Run()
		cancel()
		if err == nil {
			return true
		}
	}
	return false
}

// linuxClipboardPlatform wraps kasuganosora/ui's Linux Platform (whose GetClipboardText/SetClipboardText
// are stubs) with real X11 ICCCM + Wayland/X11 CLI + in-process clipboard support.
type linuxClipboardPlatform struct {
	platform.Platform
	mu         sync.RWMutex
	lastCopied string
	readFn     func() (string, bool)
	writeFn    func(string) bool
}

func newLinuxClipboardPlatform(base platform.Platform) *linuxClipboardPlatform {
	return &linuxClipboardPlatform{
		Platform: base,
		readFn: func() (string, bool) {
			if s, ok := readX11ClipboardSelection("CLIPBOARD"); ok && s != "" {
				return s, true
			}
			if s, ok := readCLIClipboard(); ok && s != "" {
				return s, true
			}
			return "", false
		},
		writeFn: writeCLIClipboard,
	}
}

func (c *linuxClipboardPlatform) GetClipboardText() string {
	if c == nil {
		return ""
	}
	if c.readFn != nil {
		if s, ok := c.readFn(); ok && s != "" {
			return s
		}
	}
	if c.Platform != nil {
		if s := c.Platform.GetClipboardText(); s != "" {
			return s
		}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastCopied
}

func (c *linuxClipboardPlatform) SetClipboardText(text string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.lastCopied = text
	c.mu.Unlock()
	if c.writeFn != nil {
		c.writeFn(text)
	}
	if c.Platform != nil {
		c.Platform.SetClipboardText(text)
	}
}

// shiftASCIIChar upgrades unshifted US-ASCII characters when Shift is held on Linux X11,
// working around kasuganosora/ui's XLookupKeysym(kev, 0) unshifted column lookup.
func shiftASCIIChar(ch rune) rune {
	if ch >= 'a' && ch <= 'z' {
		return ch - 'a' + 'A'
	}
	switch ch {
	case '`':
		return '~'
	case '1':
		return '!'
	case '2':
		return '@'
	case '3':
		return '#'
	case '4':
		return '$'
	case '5':
		return '%'
	case '6':
		return '^'
	case '7':
		return '&'
	case '8':
		return '*'
	case '9':
		return '('
	case '0':
		return ')'
	case '-':
		return '_'
	case '=':
		return '+'
	case '[':
		return '{'
	case ']':
		return '}'
	case '\\':
		return '|'
	case ';':
		return ':'
	case '\'':
		return '"'
	case ',':
		return '<'
	case '.':
		return '>'
	case '/':
		return '?'
	}
	return ch
}

func installX11ShiftCapture(tree *core.Tree, rootID core.ElementID) {
	tree.AddHandler(rootID, event.KeyPress, func(e *event.Event) {
		if e.Phase != event.PhaseCapture {
			return
		}
		if e.Modifiers.Shift && !e.Modifiers.Ctrl && !e.Modifiers.Alt && !e.Modifiers.Super {
			e.Char = shiftASCIIChar(e.Char)
		}
	})
}
