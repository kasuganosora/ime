//go:build linux

package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	ime "github.com/kasuganosora/ime/core"
	ui "github.com/kasuganosora/ui"
	"github.com/kasuganosora/ui/core"
	m "github.com/kasuganosora/ui/math"
	"github.com/kasuganosora/ui/theme"
	"github.com/kasuganosora/ui/widget"
)

const (
	width  = 760
	height = 740
)

var (
	accent = m.ColorHex("#9ad957")
	ink    = m.ColorHex("#f0f2f1")
	muted  = m.ColorHex("#a3abae")
	dimmed = m.ColorHex("#636a6e")
)

var systemCJKFontCandidates = []string{
	// Debian / Ubuntu (fonts-noto-cjk, fonts-wqy-microhei, fonts-wqy-zenhei)
	"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
	// Fedora / RHEL / Alma / Rocky (google-noto-sans-cjk-fonts, google-noto-sans-cjk-vf-fonts, wqy-microhei-fonts)
	"/usr/share/fonts/google-noto-sans-cjk-fonts/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/google-noto-sans-cjk-vf-fonts/NotoSansCJK-VF.otf.ttc",
	"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/google-noto-vf/NotoSansCJK-VF.otf.ttc",
	// openSUSE (google-noto-sans-cjk-fonts)
	"/usr/share/fonts/truetype/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/truetype/NotoSansCJKsc-Regular.otf",
	// Arch / Gentoo / Alpine (noto-fonts-cjk, wqy-microhei)
	"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/noto/NotoSansCJKsc-Regular.otf",
	// WenQuanYi fallbacks across distros
	"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
	"/usr/share/fonts/wqy-microhei-fonts/wqy-microhei.ttc",
	"/usr/share/fonts/wenquanyi/wqy-microhei/wqy-microhei.ttc",
	"/usr/share/fonts/wqy-microhei/wqy-microhei.ttc",
	"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
	"/usr/share/fonts/wqy-zenhei-fonts/wqy-zenhei.ttc",
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func resolveCJKFontFrom(candidates []string, fcMatch func() string) string {
	for _, p := range candidates {
		if isRegularFile(p) {
			return p
		}
	}
	if fcMatch != nil {
		if p := strings.TrimSpace(fcMatch()); isRegularFile(p) {
			return p
		}
	}
	return ""
}

func resolveSystemCJKFont() string {
	return resolveCJKFontFrom(systemCJKFontCandidates, func() string {
		out, err := exec.Command("fc-match", "-f", "%{file}", "sans-serif:lang=zh-cn").Output()
		if err != nil {
			return ""
		}
		return string(out)
	})
}

func main() {
	if os.Getenv("DISPLAY") == "" {
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			fmt.Fprintln(os.Stderr, "sora-preferences: 未检测到 X11/XWayland 显示环境（DISPLAY 为空），请安装并启用 xwayland，或直接编辑 ~/.config/imecore/preferences.json。")
		} else {
			fmt.Fprintln(os.Stderr, "sora-preferences: 未检测到图形桌面环境（DISPLAY 为空），请在桌面会话中运行，或直接编辑 ~/.config/imecore/preferences.json。")
		}
		os.Exit(1)
	}
	runtime.LockOSThread()
	app, err := ui.NewApp(ui.AppOptions{
		Title:  "Sora 首选项",
		Width:  width,
		Height: height,
		Font:   resolveSystemCJKFont(),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "sora-preferences: 无法初始化图形窗口（请确认已安装 X11 与 Vulkan 驱动，如 mesa-vulkan-drivers）：%v\n", err)
		os.Exit(1)
	}
	defer app.Destroy()
	app.Window().SetMinSize(width, height)
	t := theme.Dark()
	t.Primary, t.TextPrimary, t.TextSecondary = accent, ink, muted
	t.PrimaryHover, t.PrimaryActive = m.ColorHex("#76b638"), m.ColorHex("#54962b")
	t.BgPrimary, t.Border = m.ColorHex("#1b1d20"), m.ColorHex("#41454a")
	t.FontSizeMD = 13
	app.SetTheme(t)
	app.Config().FocusBorderColor = accent
	app.Config().Platform = newLinuxClipboardPlatform(app.Config().Platform)

	root := app.LoadHTML(`<div id="preferences"></div>`).QueryByID("preferences").(*widget.Div)
	p, loadErr := ime.LoadPreferences()
	editor := &window{tree: app.Tree(), cfg: app.Config(), root: root, p: p}
	defer editor.destroy()
	editor.build(func() { app.Window().SetShouldClose(true) })
	if loadErr != nil {
		editor.status.SetText("读取失败，保存将覆盖原有设置")
	}
	app.SetOnLayout(editor.layout)
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// Use one centered form for every page. Only the visible page is attached
// to the widget tree so hidden controls never receive clicks.
type window struct {
	tree             *core.Tree
	cfg              *widget.Config
	root             *widget.Div
	page             *widget.Div
	status           *widget.Text
	userDictSummary  *widget.Text
	composer         *inlineComposer
	dictTab          *dictTabState
	p                ime.Preferences
	preferencesDirty bool
	layouts          []func(float32, float32)
	reset            []func()
}

func (w *window) destroy() {
	if w.composer != nil {
		w.composer.destroy()
	}
}

func (w *window) put(parent *widget.Div, item widget.Widget, x, y, b, h float32) {
	parent.AppendChild(item)
	w.layouts = append(w.layouts, func(dx, dy float32) {
		w.tree.SetLayout(item.ElementID(), core.LayoutResult{Bounds: m.NewRect(dx+x, dy+y, b, h)})
	})
}

func (w *window) layout(tree *core.Tree, root widget.Widget, b, h float32) {
	tree.SetLayout(root.ElementID(), core.LayoutResult{Bounds: m.NewRect(0, 0, b, h)})
	for _, place := range w.layouts {
		place(max(0, (b-width)/2), max(0, (h-height)/2))
	}
}

func (w *window) label(parent *widget.Div, text string, x, y, b, size float32, color m.Color) *widget.Text {
	t := widget.NewText(w.tree, text, w.cfg)
	t.SetFontSize(size * 0.875)
	t.SetColor(color)
	w.put(parent, t, x, y, b, 26)
	return t
}

func (w *window) section(panel *widget.Div, name string, y, h float32) {
	w.label(panel, name, 30, y, 640, 14, accent)
	box := widget.NewDiv(w.tree, w.cfg)
	box.SetBgColor(m.ColorHex("#272a2e"))
	box.SetBorderRadius(10)
	w.put(panel, box, 26, y+32, width-52, h)
}

func (w *window) changed() {
	w.preferencesDirty = true
	w.status.SetText("有未保存的更改")
}

func (w *window) choice(panel *widget.Div, y float32, title, left, right string, field *bool) {
	w.label(panel, title, 48, y, 260, 15, ink)
	group := widget.NewRadioGroup()
	for i, text := range []string{left, right} {
		r := widget.NewRadio(w.tree, text, w.cfg)
		group.Add(r)
		w.put(panel, r, 360+float32(i)*185, y-2, 165, 30)
	}
	sync := func() {
		if *field {
			group.SetValue(right)
		} else {
			group.SetValue(left)
		}
	}
	sync()
	w.reset = append(w.reset, sync)
	group.OnChange(func(v string) { *field = v == right; w.changed() })
}

type toggleControl struct {
	sw         *widget.Switch
	setEnabled func(bool)
}

func (w *window) toggle(panel *widget.Div, y float32, title, note string, field *bool) toggleControl {
	var titleText, noteText *widget.Text
	if note != "" {
		titleText = w.label(panel, title, 48, y-12, 560, 15, ink)
		noteText = w.label(panel, note, 48, y+12, 595, 13, muted)
	} else {
		titleText = w.label(panel, title, 48, y, 590, 15, ink)
	}
	sw := widget.NewSwitch(w.tree, w.cfg)
	sw.SetValue(*field)
	sw.OnChange(func(on bool) { *field = on; w.changed() })
	w.reset = append(w.reset, func() { sw.SetValue(*field) })
	w.put(panel, sw, width-94, y-2, 50, 30)
	setEnabled := func(enabled bool) {
		sw.SetDisabled(!enabled)
		if enabled {
			titleText.SetColor(ink)
			if noteText != nil {
				noteText.SetColor(muted)
			}
		} else {
			titleText.SetColor(muted)
			if noteText != nil {
				noteText.SetColor(dimmed)
			}
		}
	}
	return toggleControl{sw: sw, setEnabled: setEnabled}
}

func (w *window) refreshUserDictSummary() {
	if w.userDictSummary == nil {
		return
	}
	total, pinned, exists := InspectUserDictSummary("")
	if !exists || total == 0 {
		w.userDictSummary.SetText("本地学习统计：暂无已记录的学习词条")
		return
	}
	w.userDictSummary.SetText(fmt.Sprintf("本地学习统计：已记录 %d 条选词历史（含 %d 条置顶词）", total, pinned))
}

func (w *window) general(panel *widget.Div) {
	w.section(panel, "初始状态", 116, 166)
	w.choice(panel, 161, "输入语言", "中文", "英文", &w.p.English)
	w.choice(panel, 199, "字符宽度", "半角", "全角", &w.p.FullWidth)
	w.choice(panel, 237, "标点符号", "中文标点", "英文标点", &w.p.ASCIIPunctuation)
	w.choice(panel, 275, "中文输出", "简体", "繁體", &w.p.Traditional)
	w.section(panel, "候选栏", 329, 134)
	w.choice(panel, 375, "排列方向", "水平", "垂直", &w.p.Vertical)
	w.choice(panel, 413, "显示内容", "仅词语", "词语和拼音", &w.p.ShowPinyin)
	w.label(panel, "每页候选数", 48, 451, 190, 15, ink)
	n := w.label(panel, strconv.Itoa(w.p.PageSize), width-71, 451, 24, 16, accent)
	s := widget.NewSlider(w.tree, w.cfg)
	s.SetMin(1)
	s.SetMax(9)
	s.SetStep(1)
	s.SetValue(float32(w.p.PageSize))
	s.SetShowTooltip(false)
	s.OnChange(func(v float32) { w.p.PageSize = int(v); n.SetText(strconv.Itoa(w.p.PageSize)); w.changed() })
	w.reset = append(w.reset, func() {
		s.SetValue(float32(w.p.PageSize))
		n.SetText(strconv.Itoa(w.p.PageSize))
	})
	w.put(panel, s, 360, 448, 305, 32)
	w.section(panel, "候选词", 510, 70)
	w.toggle(panel, 564, "动态调整候选词顺序", "根据使用频率、最近选词和前文调整排序", &w.p.Personalize)
}

func (w *window) build(closeWindow func()) {
	if w.cfg != nil {
		if _, ok := w.cfg.Platform.(*linuxClipboardPlatform); !ok {
			w.cfg.Platform = newLinuxClipboardPlatform(w.cfg.Platform)
		}
		if w.cfg.FocusBorderColor == (m.Color{}) {
			w.cfg.FocusBorderColor = accent
		}
	}
	w.composer = newInlineComposer(w.tree)
	// Install composer capture handler first, then X11 Shift ASCII upgrade handler.
	w.composer.installCaptureHandlers(w.root.ElementID())
	installX11ShiftCapture(w.tree, w.root.ElementID())

	w.root.SetBgColor(w.cfg.BgColor)
	w.label(w.root, "Sora", 28, 18, 83, 23, accent)
	w.label(w.root, "首选项", 108, 19, 150, 18, ink)
	pages := []string{"常规", "拼音模式", "模糊音", "词典", "用户词典", "用户数据", "快捷键", "日语", "关于"}
	content := map[string]*widget.Div{}
	var headers []widget.TabPanel
	for _, name := range pages {
		headers = append(headers, widget.TabPanel{Label: name, Value: name})
		content[name] = widget.NewDiv(w.tree, w.cfg)
	}
	tabs := widget.NewTabs(w.tree, headers, w.cfg)
	tabs.SetFontSize(13)
	// Distribute the spare width across the actual glyph runs. Font fallback
	// changes their advances on different Linux desktops.
	w.layouts = append(w.layouts, func(_, _ float32) {
		free := float32(width - 52)
		if r := w.cfg.TextRenderer; r != nil {
			for _, name := range pages {
				free -= r.MeasureText(name, tabs.FontSize())
			}
			pad := max(1, free/(2*float32(len(pages))))
			if tabs.TabPadding() != pad {
				tabs.SetTabPadding(pad)
			}
		}
	})
	tabs.OnChange(func(v string) {
		w.composer.reset()
		w.root.RemoveChild(w.page)
		w.page = content[v]
		w.root.AppendChild(w.page)
		if v == "用户数据" {
			w.refreshUserDictSummary()
		}
	})
	w.put(w.root, tabs, 26, 60, width-52, 40)
	w.page = content[pages[0]]
	w.root.AppendChild(w.page)
	w.layouts = append(w.layouts, func(dx, dy float32) {
		w.tree.SetLayout(w.page.ElementID(), core.LayoutResult{Bounds: m.NewRect(dx+26, dy+105, width-52, 564)})
	})
	w.general(w.page)

	p := content["拼音模式"]
	w.section(p, "拼音输入", 116, 86)
	w.toggle(p, 178, "简拼与混拼", "全拼始终可用，开启后也可以用首字母或部分音节输入", &w.p.Abbreviations)
	w.section(p, "拼写与键盘纠错", 242, 152)
	typoCtl := w.toggle(p, 302, "纠正拼写错误", "自动修正邻键误触、多按、漏按、字母颠倒及 gn/iou/uen 等拼写", &w.p.TypoCorrection)
	preferCtl := w.toggle(p, 370, "允许纠错结果作为首选", "启用拼写纠错后，优先显示匹配度高的整句纠错结果", &w.p.PreferCorrection)
	syncTypo := func() { preferCtl.setEnabled(w.p.TypoCorrection) }
	syncTypo()
	typoCtl.sw.OnChange(func(on bool) { w.p.TypoCorrection = on; syncTypo(); w.changed() })
	w.reset = append(w.reset, syncTypo)
	w.section(p, "拆字与笔画输入", 434, 122)
	w.toggle(p, 494, "v 模式拆字与笔画输入", "输入 v 加部件拼音或 h/s/p/n/z 笔画查生僻字（如 vhuohuo→炎、vszszh→凹）", &w.p.VMode)
	w.label(p, "候选栏自动标注生僻字读音与笔画提示，选词上屏仅提交纯汉字。", 48, 536, 650, 13, muted)

	p = content["模糊音"]
	w.section(p, "读音匹配", 116, 90)
	w.toggle(p, 180, "启用模糊音", "允许相近的声母或韵母读音参与候选匹配", &w.p.Fuzzy)
	w.section(p, "支持的常用读音", 257, 185)
	for row, pairs := range [][]string{
		{"z / zh", "c / ch", "s / sh"},
		{"n / l", "l / r", "h / f"},
		{"in / ing", "en / eng", "an / ang"},
		{"ian / iang", "uan / uang"},
	} {
		y := float32(309 + row*39)
		if row%2 == 0 {
			w.label(p, []string{"声母", "韵母"}[row/2], 48, y, 110, 15, ink)
		}
		for col, pair := range pairs {
			w.label(p, pair, float32(205+col*170), y, 150, 15, muted)
		}
	}
	w.label(p, "固定拼写纠错（gn/mg/iou/uei/uen、ü/v）归属键盘纠错，关闭模糊音仍可保留。", 32, 497, 680, 14, muted)

	p = content["词典"]
	w.section(p, "系统词典", 116, 214)
	w.toggle(p, 178, "候选词智能排序", "结合本地模型与整句上下文对候选词重新排序", &w.p.Rerank)
	w.toggle(p, 248, "下一词联想", "回到已有中文前文的输入框时，显示可能的后续词语", &w.p.Association)
	w.choice(p, 308, "候选排列", "综合排序", "长拼音优先", &w.p.LongPinyinFirst)
	w.label(p, "联想使用本地词典和已学习的搭配。按 Esc 可以收起候选栏。", 32, 383, 680, 14, muted)

	p = content["用户数据"]
	w.section(p, "本地学习", 116, 226)
	learnCtl := w.toggle(p, 178, "学习选过的词", "关闭后暂停记录新选择，已有词条会保留", &w.p.Learn)
	phrasesCtl := w.toggle(p, 248, "将分段选词记为新词", "启用学习后，将分次选中的词合并为一条记录", &w.p.LearnPhrases)
	ctxCtl := w.toggle(p, 318, "学习前后词搭配", "启用学习后，记录光标前的一个中文词和本次选择", &w.p.LearnContext)
	syncLearn := func() {
		phrasesCtl.setEnabled(w.p.Learn)
		ctxCtl.setEnabled(w.p.Learn)
	}
	syncLearn()
	learnCtl.sw.OnChange(func(on bool) { w.p.Learn = on; syncLearn(); w.changed() })
	w.reset = append(w.reset, syncLearn)

	w.section(p, "词库管理", 394, 152)
	w.label(p, "Ctrl + ↑ 置顶       Ctrl + ↓ 取消置顶       Ctrl + Delete 删除学习记录", 48, 444, 650, 15, ink)
	w.label(p, "词库保存在本机。无痕模式下输入法不会记录新选词。", 48, 480, 650, 14, muted)
	w.userDictSummary = w.label(p, "", 48, 514, 650, 13, accent)
	w.refreshUserDictSummary()

	p = content["快捷键"]
	w.section(p, "切换中英文", 116, 108)
	w.toggle(p, 166, "单按 Shift", "", &w.p.ShiftSwitch)
	w.toggle(p, 210, "Ctrl + 空格", "", &w.p.CtrlSpaceSwitch)
	w.section(p, "输入与状态切换", 272, 286)
	for i, pair := range [][2]string{
		{"简繁切换", "Ctrl + Shift + F"},
		{"中英文标点", "Ctrl + 句点"},
		{"全角与半角", "Shift + 空格"},
		{"选词 / 移动高亮", "1 – 9 或空格 / ↑ ↓"},
		{"翻页", "Page Up / Down、Tab / Shift+Tab、- / ="},
		{"编辑拼音光标", "← / → / Home / End / Backspace"},
		{"上屏原文 / 取消", "Enter / Esc"},
	} {
		y := float32(318 + i*37)
		w.label(p, pair[0], 48, y, 220, 15, ink)
		w.label(p, pair[1], 290, y, 420, 15, muted)
	}

	p = content["日语"]
	w.section(p, "日语输入源初始状态", 116, 166)
	w.choice(p, 161, "初始输入语言", "日语", "英文", &w.p.JAEnglish)
	w.choice(p, 199, "字符宽度", "半角", "全角", &w.p.JAFullWidth)
	w.choice(p, 237, "标点符号", "日文标点", "ASCII 标点", &w.p.JAASCIIPunctuation)
	w.label(p, "仅影响 Sora 日本語 输入源，不改变中文入口。", 48, 282, 650, 13, muted)
	w.section(p, "候选栏", 329, 134)
	w.toggle(p, 375, "显示假名读音", "在日语候选明细中显示词典读音，不写入上屏文本", &w.p.JAShowReading)
	w.label(p, "每页候选数", 48, 451, 190, 15, ink)
	jaCount := w.label(p, strconv.Itoa(w.p.JAPageSize), width-71, 451, 24, 16, accent)
	jaSlider := widget.NewSlider(w.tree, w.cfg)
	jaSlider.SetMin(1)
	jaSlider.SetMax(9)
	jaSlider.SetStep(1)
	jaSlider.SetValue(float32(w.p.JAPageSize))
	jaSlider.SetShowTooltip(false)
	jaSlider.OnChange(func(v float32) {
		w.p.JAPageSize = int(v)
		jaCount.SetText(strconv.Itoa(w.p.JAPageSize))
		w.changed()
	})
	w.reset = append(w.reset, func() {
		jaSlider.SetValue(float32(w.p.JAPageSize))
		jaCount.SetText(strconv.Itoa(w.p.JAPageSize))
	})
	w.put(p, jaSlider, 360, 448, 305, 32)
	w.section(p, "独立性", 510, 70)
	w.label(p, "日语设置损坏时只回退日语默认值；中文配置与输入行为不受影响。", 48, 563, 650, 13, muted)

	p = content["关于"]
	w.section(p, "关于 Sora", 116, 195)
	w.label(p, "Sora 拼音输入法", 48, 178, 450, 23, ink)
	w.label(p, "版本 "+ime.Version, 48, 220, 460, 15, muted)
	w.label(p, "全拼、简拼、拆字笔画、纠错和联想都在本机完成，支持 Fcitx5 与 IBus 状态栏切换。", 48, 264, 650, 15, ink)
	w.label(p, "github.com/kasuganosora/ime", 48, 300, 565, 14, muted)

	w.status = w.label(w.root, "", 148, 688, 366, 13, muted)
	w.dictTab = w.buildCustomDictTab(content["用户词典"])

	button := func(title string, x, b float32, fn func()) *widget.Button {
		cfg := *w.cfg
		cfg.PrimaryColor = m.ColorHex("#38762a")
		btn := widget.NewButton(w.tree, title, &cfg)
		btn.OnClick(fn)
		w.put(w.root, btn, x, 682, b, 38)
		return btn
	}
	button("恢复默认", 26, 106, func() {
		w.p = ime.DefaultPreferences()
		for _, sync := range w.reset {
			sync()
		}
		w.changed()
	})
	button("关闭", 526, 94, closeWindow)
	save := button("保存", 632, 102, func() {
		if w.dictTab != nil && w.dictTab.hasPendingDraft() {
			if !w.dictTab.submitForm() {
				return
			}
		}
		if err := w.p.Save(); err != nil {
			log.Print(err)
			if w.p.English && !w.p.ShiftSwitch && !w.p.CtrlSpaceSwitch {
				w.status.SetText("英文启动需保留一种切换快捷键")
			} else if w.p.JAEnglish && !w.p.ShiftSwitch && !w.p.CtrlSpaceSwitch {
				w.status.SetText("日语英文启动需保留一种切换快捷键")
			} else {
				w.status.SetText("保存失败，请检查配置目录权限")
			}
			return
		}
		w.preferencesDirty = false
		w.status.SetText("已保存并立即生效")
	})
	save.SetTheme(widget.ThemePrimary)
}
