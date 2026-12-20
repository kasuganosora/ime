//go:build linux

package main

import (
	"log"
	"runtime"
	"strconv"

	ime "github.com/kasuganosora/ime/core"
	ui "github.com/kasuganosora/ui"
	"github.com/kasuganosora/ui/core"
	m "github.com/kasuganosora/ui/math"
	"github.com/kasuganosora/ui/theme"
	"github.com/kasuganosora/ui/widget"
)

const (
	width  = 672
	height = 690
)

var (
	accent = m.ColorHex("#9ad957")
	ink    = m.ColorHex("#f0f2f1")
	muted  = m.ColorHex("#a3abae")
)

func main() {
	runtime.LockOSThread()
	app, err := ui.NewApp(ui.AppOptions{Title: "Sora 首选项", Width: width, Height: height})
	if err != nil {
		log.Fatal(err)
	}
	defer app.Destroy()
	app.Window().SetMinSize(width, height)
	t := theme.Dark()
	t.Primary, t.TextPrimary, t.TextSecondary = accent, ink, muted
	t.PrimaryHover, t.PrimaryActive = m.ColorHex("#76b638"), m.ColorHex("#54962b")
	t.BgPrimary, t.Border = m.ColorHex("#1b1d20"), m.ColorHex("#41454a")
	t.FontSizeMD = 13
	app.SetTheme(t)
	root := app.LoadHTML(`<div id="preferences"></div>`).QueryByID("preferences").(*widget.Div)
	p, loadErr := ime.LoadPreferences()
	editor := &window{tree: app.Tree(), cfg: app.Config(), root: root, p: p}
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
	tree    *core.Tree
	cfg     *widget.Config
	root    *widget.Div
	page    *widget.Div
	status  *widget.Text
	p       ime.Preferences
	layouts []func(float32, float32)
	reset   []func()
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
	w.label(panel, name, 30, y, 580, 14, accent)
	box := widget.NewDiv(w.tree, w.cfg)
	box.SetBgColor(m.ColorHex("#272a2e"))
	box.SetBorderRadius(10)
	w.put(panel, box, 26, y+32, width-52, h)
}

func (w *window) changed() { w.status.SetText("有未保存的更改") }

func (w *window) choice(panel *widget.Div, y float32, title, left, right string, field *bool) {
	w.label(panel, title, 48, y, 240, 15, ink)
	group := widget.NewRadioGroup()
	for i, text := range []string{left, right} {
		r := widget.NewRadio(w.tree, text, w.cfg)
		group.Add(r)
		w.put(panel, r, 299+float32(i)*169, y-2, 145, 30)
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

func (w *window) toggle(panel *widget.Div, y float32, title, note string, field *bool) {
	if note != "" {
		w.label(panel, title, 48, y-12, 475, 15, ink)
		w.label(panel, note, 48, y+12, 520, 13, muted)
	} else {
		w.label(panel, title, 48, y, 510, 15, ink)
	}
	sw := widget.NewSwitch(w.tree, w.cfg)
	sw.SetValue(*field)
	sw.OnChange(func(on bool) { *field = on; w.changed() })
	w.reset = append(w.reset, func() { sw.SetValue(*field) })
	w.put(panel, sw, 578, y-2, 50, 30)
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
	n := w.label(panel, strconv.Itoa(w.p.PageSize), 601, 451, 22, 16, accent)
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
	w.put(panel, s, 299, 448, 278, 32)
	w.section(panel, "候选词", 510, 70)
	w.toggle(panel, 564, "动态调整候选词顺序", "根据使用频率、最近选词和前文调整排序", &w.p.Personalize)
}

func (w *window) build(closeWindow func()) {
	w.root.SetBgColor(w.cfg.BgColor)
	w.label(w.root, "Sora", 28, 18, 83, 23, accent)
	w.label(w.root, "首选项", 108, 19, 150, 18, ink)
	pages := []string{"常规", "拼音模式", "模糊音", "词典", "用户数据", "快捷键", "关于"}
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
		w.root.RemoveChild(w.page)
		w.page = content[v]
		w.root.AppendChild(w.page)
	})
	w.put(w.root, tabs, 26, 60, width-52, 40)
	w.page = content[pages[0]]
	w.root.AppendChild(w.page)
	w.layouts = append(w.layouts, func(dx, dy float32) {
		w.tree.SetLayout(w.page.ElementID(), core.LayoutResult{Bounds: m.NewRect(dx+26, dy+105, width-52, 508)})
	})
	w.general(w.page)
	p := content["拼音模式"]
	w.section(p, "拼音输入", 116, 90)
	w.toggle(p, 180, "简拼与混拼", "全拼始终可用，开启后也可以用首字母或部分音节输入", &w.p.Abbreviations)
	w.section(p, "键盘纠错", 258, 155)
	w.toggle(p, 320, "纠正拼写错误", "尝试修正邻键误触、多按、漏按和相邻字母颠倒", &w.p.TypoCorrection)
	w.toggle(p, 390, "允许纠错结果作为首选", "启用键盘纠错后，优先显示匹配度高的纠错结果", &w.p.PreferCorrection)
	p = content["模糊音"]
	w.section(p, "读音匹配", 116, 90)
	w.toggle(p, 180, "启用模糊音", "允许相近的读音参与候选匹配，同时启用内置拼写规则", &w.p.Fuzzy)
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
			w.label(p, pair, float32(185+col*155), y, 144, 15, muted)
		}
	}
	w.label(p, "只想纠正键盘误触时，可以关闭模糊音，保留拼音模式中的键盘纠错。", 32, 497, 605, 14, muted)
	p = content["词典"]
	w.section(p, "系统词典", 116, 214)
	w.toggle(p, 178, "候选词智能排序", "结合本地模型与整句上下文对候选词重新排序", &w.p.Rerank)
	w.toggle(p, 248, "下一词联想", "回到已有中文前文的输入框时，显示可能的后续词语", &w.p.Association)
	w.choice(p, 308, "候选排列", "综合排序", "长拼音优先", &w.p.LongPinyinFirst)
	w.label(p, "联想使用本地词典和已学习的搭配。按 Esc 可以收起候选栏。", 32, 383, 602, 14, muted)
	p = content["用户数据"]
	w.section(p, "本地学习", 116, 226)
	w.toggle(p, 178, "学习选过的词", "关闭后暂停记录新选择，已有词条会保留", &w.p.Learn)
	w.toggle(p, 248, "将分段选词记为新词", "启用学习后，将分次选中的词合并为一条记录", &w.p.LearnPhrases)
	w.toggle(p, 318, "学习前后词搭配", "启用学习后，记录光标前的一个中文词和本次选择", &w.p.LearnContext)
	w.section(p, "词库管理", 394, 120)
	w.label(p, "Ctrl + ↑ 置顶       Ctrl + ↓ 取消置顶       Ctrl + Delete 删除学习记录", 48, 447, 576, 15, ink)
	w.label(p, "词库保存在本机。恢复默认设置会保留所有个人词条。", 48, 487, 576, 14, muted)
	p = content["快捷键"]
	w.section(p, "切换中英文", 116, 112)
	w.toggle(p, 168, "单按 Shift", "", &w.p.ShiftSwitch)
	w.toggle(p, 213, "Ctrl + 空格", "", &w.p.CtrlSpaceSwitch)
	w.section(p, "输入时可用", 280, 267)
	for i, pair := range [][2]string{{"中英文标点", "Ctrl + 句点"}, {"全角与半角", "Shift + 空格"}, {"选词", "1 – 9 或空格"}, {"移动高亮", "↑ / ↓"}, {"翻页", "Page Up / Page Down 或 - / ="}, {"上屏原文", "Enter"}} {
		y := float32(330 + i*39)
		w.label(p, pair[0], 48, y, 210, 15, ink)
		w.label(p, pair[1], 295, y, 325, 15, muted)
	}
	p = content["关于"]
	w.section(p, "关于 Sora", 116, 195)
	w.label(p, "Sora 拼音输入法", 48, 178, 450, 23, ink)
	w.label(p, "版本 "+ime.Version, 48, 220, 460, 15, muted)
	w.label(p, "全拼、简拼、纠错和联想都在本机完成。", 48, 264, 575, 15, ink)
	w.label(p, "github.com/kasuganosora/ime", 48, 300, 565, 14, muted)
	w.status = w.label(w.root, "", 150, 640, 286, 13, muted)
	button := func(title string, x, b float32, fn func()) *widget.Button {
		cfg := *w.cfg
		cfg.PrimaryColor = m.ColorHex("#38762a")
		btn := widget.NewButton(w.tree, title, &cfg)
		btn.OnClick(fn)
		w.put(w.root, btn, x, 634, b, 38)
		return btn
	}
	button("恢复默认", 26, 106, func() {
		w.p = ime.DefaultPreferences()
		for _, sync := range w.reset {
			sync()
		}
		w.changed()
	})
	button("关闭", 444, 90, closeWindow)
	save := button("保存", 546, 100, func() {
		if err := w.p.Save(); err != nil {
			log.Print(err)
			if w.p.English && !w.p.ShiftSwitch && !w.p.CtrlSpaceSwitch {
				w.status.SetText("英文启动需保留一种切换快捷键")
			} else {
				w.status.SetText("保存失败，请检查配置目录权限")
			}
			return
		}
		w.status.SetText("已保存，重新聚焦输入框后生效")
	})
	save.SetTheme(widget.ThemePrimary)
}
