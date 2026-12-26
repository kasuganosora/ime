//go:build linux

package main

import (
	"fmt"
	"strings"

	"github.com/kasuganosora/ui/core"
	"github.com/kasuganosora/ui/event"
	m "github.com/kasuganosora/ui/math"
	"github.com/kasuganosora/ui/widget"
)

const dictPageRows = 7

type dictRowSlot struct {
	bg        *widget.Div
	wordLbl   *widget.Text
	pinyinLbl *widget.Text
	weightLbl *widget.Text
	editBtn   *widget.Button
	delBtn    *widget.Button
}

type dictTabState struct {
	w        *window
	panel    *widget.Div
	dictPath string
	entries  []CustomDictEntry
	filtered []int
	page     int
	editIdx  int
	weight   int

	lastTextTarget *widget.Input

	formTitle     *widget.Text
	imeToggleBtn  *widget.Button
	pasteBtn      *widget.Button
	wordInput     *widget.Input
	pinyinInput   *widget.Input
	weightBtn     *widget.Button
	submitBtn     *widget.Button
	cancelEditBtn *widget.Button

	hintLabel    *widget.Text
	preeditLabel *widget.Text
	candBtns     [inlineCandPageSize]*widget.Button
	candPrevBtn  *widget.Button
	candNextBtn  *widget.Button

	countLabel  *widget.Text
	searchInput *widget.Input
	emptyLabel  *widget.Text
	rows        [dictPageRows]dictRowSlot

	pageLabel   *widget.Text
	prevPageBtn *widget.Button
	nextPageBtn *widget.Button
}

func (w *window) buildCustomDictTab(panel *widget.Div) *dictTabState {
	path, _ := CustomDictPath()
	entries, loadErr := LoadCustomDictEntries(path)
	dt := &dictTabState{
		w:        w,
		panel:    panel,
		dictPath: path,
		entries:  entries,
		editIdx:  -1,
		weight:   DefaultCustomWordWeight,
	}

	makeBtn := func(parent *widget.Div, label string, x, y, bw, bh float32, primary bool, fn func()) *widget.Button {
		cfg := *w.cfg
		if primary {
			cfg.PrimaryColor = m.ColorHex("#38762a")
		}
		btn := widget.NewButton(w.tree, label, &cfg)
		btn.SetFontSize(12)
		if primary {
			btn.SetTheme(widget.ThemePrimary)
		} else {
			btn.SetVariant(widget.ButtonOutline)
		}
		btn.OnClick(fn)
		w.put(parent, btn, x, y, bw, bh)
		return btn
	}

	makeInput := func(parent *widget.Div, placeholder string, x, y, iw, ih float32) *widget.Input {
		inp := widget.NewInput(w.tree, w.cfg)
		inp.SetPlaceholder(placeholder)
		inp.SetClearable(true)
		inp.SetFontSize(13)
		inp.SetFillColor(m.ColorHex("#1b1d20"))
		w.tree.SetFocusable(inp.ElementID(), true)
		w.put(parent, inp, x, y, iw, ih)
		return inp
	}

	// ---- Top section: Add / Edit entry + Inline Pinyin composer ----
	dt.formTitle = w.label(panel, "添加自定义词条", 30, 112, 320, 14, accent)
	dt.imeToggleBtn = makeBtn(panel, "内置输入: 拼 中", 522, 108, 136, 28, false, func() {
		w.composer.toggleMode()
	})
	dt.pasteBtn = makeBtn(panel, "粘贴", 666, 108, 68, 28, false, func() {
		dt.pasteClipboard()
	})

	topCard := widget.NewDiv(w.tree, w.cfg)
	topCard.SetBgColor(m.ColorHex("#272a2e"))
	topCard.SetBorderRadius(10)
	w.put(panel, topCard, 26, 142, width-52, 102)

	dt.wordInput = makeInput(panel, "词条（如 春日野穹 / T恤）", 40, 154, 206, 34)
	dt.pinyinInput = makeInput(panel, "拼音（留空自动推导）", 254, 154, 234, 34)
	dt.lastTextTarget = dt.wordInput

	dt.weightBtn = makeBtn(panel, "优先级: 优先", 496, 154, 92, 34, false, func() {
		dt.weight = NextCustomWeightPreset(dt.weight)
		dt.syncFormChrome()
	})
	dt.submitBtn = makeBtn(panel, "添加", 596, 154, 124, 34, true, func() {
		dt.submitForm()
	})
	dt.cancelEditBtn = makeBtn(panel, "取消", 674, 154, 46, 34, false, func() {
		dt.cancelEdit()
	})

	// Inline Pinyin composer strip / Auto-pinyin live preview strip
	dt.hintLabel = w.label(panel, "", 42, 203, 676, 13, muted)
	dt.preeditLabel = w.label(panel, "", 42, 203, 134, 13, accent)
	for i := 0; i < inlineCandPageSize; i++ {
		idx := i
		btn := makeBtn(panel, "", 180+float32(i)*78, 199, 74, 28, false, func() {
			_ = w.composer.selectCandidateOnPage(idx)
		})
		btn.SetLabelInset(4)
		dt.candBtns[i] = btn
	}
	dt.candPrevBtn = makeBtn(panel, "◀", 654, 199, 30, 28, false, func() {
		w.composer.pagePrev()
	})
	dt.candNextBtn = makeBtn(panel, "▶", 688, 199, 30, 28, false, func() {
		w.composer.pageNext()
	})

	// ---- Bottom section: Search + Paginated/Scrollable Dictionary List ----
	dt.countLabel = w.label(panel, "自定义词条（共 0 条）", 30, 263, 380, 14, accent)
	dt.searchInput = makeInput(panel, "搜索词条 / 拼音 / 简拼...", 474, 257, 260, 32)

	listCard := widget.NewDiv(w.tree, w.cfg)
	listCard.SetBgColor(m.ColorHex("#272a2e"))
	listCard.SetBorderRadius(10)
	w.put(panel, listCard, 26, 296, width-52, 368)
	w.tree.AddHandler(listCard.ElementID(), event.MouseWheel, func(e *event.Event) {
		if e.WheelDY < 0 {
			dt.nextPage()
		} else if e.WheelDY > 0 {
			dt.prevPage()
		}
	})

	w.label(panel, "词条", 44, 305, 190, 13, muted)
	w.label(panel, "拼音", 244, 305, 270, 13, muted)
	w.label(panel, "优先级", 524, 305, 70, 13, muted)
	w.label(panel, "操作", 616, 305, 96, 13, muted)

	topRule := widget.NewDiv(w.tree, w.cfg)
	topRule.SetBgColor(m.ColorHex("#363a3f"))
	w.put(panel, topRule, 38, 332, width-76, 1)

	for i := 0; i < dictPageRows; i++ {
		slotIdx := i
		ry := float32(338 + i*40)
		rowBg := widget.NewDiv(w.tree, w.cfg)
		rowBg.SetBorderRadius(6)
		w.put(panel, rowBg, 34, ry, width-68, 36)

		wordLbl := w.label(panel, "", 44, ry+6, 192, 14, ink)
		pyLbl := w.label(panel, "", 244, ry+6, 272, 13, muted)
		wtLbl := w.label(panel, "", 524, ry+6, 70, 13, accent)

		editBtn := makeBtn(panel, "编辑", 600, ry+4, 54, 28, false, func() {
			dt.startEditSlot(slotIdx)
		})
		delCfg := *w.cfg
		delBtn := widget.NewButton(w.tree, "删除", &delCfg)
		delBtn.SetFontSize(12)
		delBtn.SetTheme(widget.ThemeDanger)
		delBtn.SetVariant(widget.ButtonOutline)
		delBtn.OnClick(func() {
			dt.deleteSlot(slotIdx)
		})
		w.put(panel, delBtn, 660, ry+4, 54, 28)

		dt.rows[i] = dictRowSlot{
			bg:        rowBg,
			wordLbl:   wordLbl,
			pinyinLbl: pyLbl,
			weightLbl: wtLbl,
			editBtn:   editBtn,
			delBtn:    delBtn,
		}
	}

	dt.emptyLabel = w.label(panel, "", 48, 456, 664, 14, muted)

	botRule := widget.NewDiv(w.tree, w.cfg)
	botRule.SetBgColor(m.ColorHex("#363a3f"))
	w.put(panel, botRule, 38, 622, width-76, 1)

	w.label(panel, "~/.config/imecore/custom.dict.yaml · 保存后即时热加载", 44, 631, 400, 12, dimmed)
	dt.pageLabel = w.label(panel, "第 1 / 1 页", 458, 631, 114, 13, muted)
	dt.prevPageBtn = makeBtn(panel, "◀ 上页", 576, 628, 68, 28, false, func() {
		dt.prevPage()
	})
	dt.nextPageBtn = makeBtn(panel, "下页 ▶", 650, 628, 68, 28, false, func() {
		dt.nextPage()
	})

	// Dynamic submit/cancel button width layout when switching between Add and Edit modes.
	w.layouts = append(w.layouts, func(dx, dy float32) {
		if dt.editIdx >= 0 {
			w.tree.SetLayout(dt.submitBtn.ElementID(), core.LayoutResult{Bounds: m.NewRect(dx+596, dy+154, 72, 34)})
			w.tree.SetLayout(dt.cancelEditBtn.ElementID(), core.LayoutResult{Bounds: m.NewRect(dx+674, dy+154, 46, 34)})
		} else {
			w.tree.SetLayout(dt.submitBtn.ElementID(), core.LayoutResult{Bounds: m.NewRect(dx+596, dy+154, 124, 34)})
		}
	})

	// Wire focus, composer, live preview, Enter submission, and live search.
	w.composer.bindInput(dt.wordInput)
	w.composer.bindInput(dt.searchInput)
	w.composer.onRefresh = func() {
		dt.syncComposerBar()
	}

	dt.wordInput.OnFocus(func(string) {
		dt.lastTextTarget = dt.wordInput
		w.composer.switchTarget(dt.wordInput)
	})
	dt.pinyinInput.OnFocus(func(string) {
		dt.lastTextTarget = dt.pinyinInput
		w.composer.reset()
	})
	dt.searchInput.OnFocus(func(string) {
		dt.lastTextTarget = dt.searchInput
		w.composer.switchTarget(dt.searchInput)
	})

	dt.wordInput.OnChange(func(string) { dt.syncComposerBar() })
	dt.pinyinInput.OnChange(func(string) { dt.syncComposerBar() })
	dt.wordInput.OnEnter(func(string) { dt.submitForm() })
	dt.pinyinInput.OnEnter(func(string) { dt.submitForm() })
	dt.searchInput.OnChange(func(string) {
		dt.page = 0
		dt.refreshList()
	})

	if loadErr != nil {
		w.status.SetText("自定义词典读取异常，添加词条后将重建")
	}
	dt.syncFormChrome()
	dt.refreshList()
	dt.syncComposerBar()
	return dt
}

func (dt *dictTabState) setWidgetVisible(item widget.Widget, vis bool) {
	if item == nil {
		return
	}
	dt.w.tree.SetVisible(item.ElementID(), vis)
}

func (dt *dictTabState) pasteClipboard() {
	if dt.w.cfg == nil || dt.w.cfg.Platform == nil {
		return
	}
	target := dt.lastTextTarget
	if target == nil {
		target = dt.wordInput
	}
	dt.w.composer.reset()
	clip := dt.w.cfg.Platform.GetClipboardText()
	if strings.TrimSpace(clip) == "" {
		dt.w.status.SetText("剪贴板为空")
		dt.w.tree.SetFocused(target.ElementID(), true)
		return
	}
	insertTextIntoInput(dt.w.tree, target, clip)
	dt.w.tree.SetFocused(target.ElementID(), true)
}

func (dt *dictTabState) syncFormChrome() {
	dt.weightBtn.SetLabel("优先级: " + FormatCustomWeightLabel(dt.weight))
	if dt.editIdx >= 0 && dt.editIdx < len(dt.entries) {
		dt.formTitle.SetText(fmt.Sprintf("编辑词条：%s", dt.entries[dt.editIdx].Word))
		dt.submitBtn.SetLabel("更新")
		dt.setWidgetVisible(dt.cancelEditBtn, true)
	} else {
		dt.editIdx = -1
		dt.formTitle.SetText("添加自定义词条")
		dt.submitBtn.SetLabel("添加")
		dt.setWidgetVisible(dt.cancelEditBtn, false)
	}
}

func (dt *dictTabState) syncComposerBar() {
	if dt.w.composer.isChineseMode() {
		dt.imeToggleBtn.SetLabel("内置输入: 拼 中")
	} else {
		dt.imeToggleBtn.SetLabel("内置输入: 直输 英")
	}

	st := dt.w.composer.state()
	composing := st.Composing && !st.Associating
	if composing {
		dt.setWidgetVisible(dt.hintLabel, false)
		dt.setWidgetVisible(dt.preeditLabel, true)
		dt.preeditLabel.SetText("拼: " + st.Preedit)
		for i := 0; i < inlineCandPageSize; i++ {
			if i < len(st.Candidates) {
				dt.candBtns[i].SetLabel(formatInlineCandidateLabel(i, st.Candidates[i]))
				dt.setWidgetVisible(dt.candBtns[i], true)
			} else {
				dt.setWidgetVisible(dt.candBtns[i], false)
			}
		}
		showPager := st.TotalPages > 1
		dt.setWidgetVisible(dt.candPrevBtn, showPager)
		dt.setWidgetVisible(dt.candNextBtn, showPager)
		dt.candPrevBtn.SetDisabled(st.Page <= 0)
		dt.candNextBtn.SetDisabled(st.Page+1 >= st.TotalPages)
		return
	}

	dt.setWidgetVisible(dt.preeditLabel, false)
	for i := 0; i < inlineCandPageSize; i++ {
		dt.setWidgetVisible(dt.candBtns[i], false)
	}
	dt.setWidgetVisible(dt.candPrevBtn, false)
	dt.setWidgetVisible(dt.candNextBtn, false)
	dt.setWidgetVisible(dt.hintLabel, true)

	word := strings.TrimSpace(dt.wordInput.Value())
	rawPy := strings.TrimSpace(dt.pinyinInput.Value())
	if word != "" {
		if py, err := ResolveCustomPinyin(word, rawPy, dt.w.composer.dict()); err == nil {
			if rawPy == "" {
				dt.hintLabel.SetColor(accent)
				dt.hintLabel.SetText("自动推导拼音: " + py + "  （多音字可在右侧手动修改拼音）")
			} else {
				dt.hintLabel.SetColor(muted)
				dt.hintLabel.SetText("规范化拼音: " + py)
			}
			return
		} else if rawPy != "" {
			dt.hintLabel.SetColor(m.ColorHex("#e67e73"))
			dt.hintLabel.SetText(err.Error())
			return
		}
	}

	dt.hintLabel.SetColor(muted)
	if dt.w.composer.isChineseMode() {
		dt.hintLabel.SetText("内置拼音已开启：在词条框按键可直接拼写选词（Shift 切中英 / Enter 直输英文 / Ctrl+V 粘贴）")
	} else {
		dt.hintLabel.SetText("英文直输模式：按键直接输入字母符号（按 Shift 或点击右上角切回内置中文拼音）")
	}
}

func (dt *dictTabState) totalPages() int {
	if len(dt.filtered) == 0 {
		return 1
	}
	return (len(dt.filtered) + dictPageRows - 1) / dictPageRows
}

func (dt *dictTabState) prevPage() {
	if dt.page > 0 {
		dt.page--
		dt.refreshList()
	}
}

func (dt *dictTabState) nextPage() {
	if dt.page+1 < dt.totalPages() {
		dt.page++
		dt.refreshList()
	}
}

func (dt *dictTabState) refreshList() {
	query := dt.searchInput.Value()
	dt.filtered = FilterCustomDictEntries(dt.entries, query)
	totalPages := dt.totalPages()
	if dt.page >= totalPages {
		dt.page = totalPages - 1
	}
	if dt.page < 0 {
		dt.page = 0
	}

	if strings.TrimSpace(query) == "" {
		dt.countLabel.SetText(fmt.Sprintf("自定义词条（共 %d 条）", len(dt.entries)))
	} else {
		dt.countLabel.SetText(fmt.Sprintf("匹配 %d / %d 条词条", len(dt.filtered), len(dt.entries)))
	}
	dt.pageLabel.SetText(fmt.Sprintf("第 %d / %d 页", dt.page+1, totalPages))
	dt.prevPageBtn.SetDisabled(dt.page <= 0)
	dt.nextPageBtn.SetDisabled(dt.page+1 >= totalPages)

	if len(dt.filtered) == 0 {
		dt.setWidgetVisible(dt.emptyLabel, true)
		if len(dt.entries) == 0 {
			dt.emptyLabel.SetText("暂无自定义词条。在上方输入词条并点击「添加」，运行中的输入法将立即生效。")
		} else {
			dt.emptyLabel.SetText("未找到匹配的自定义词条。")
		}
	} else {
		dt.setWidgetVisible(dt.emptyLabel, false)
	}

	start := dt.page * dictPageRows
	for i := 0; i < dictPageRows; i++ {
		slot := dt.rows[i]
		fIdx := start + i
		if fIdx >= len(dt.filtered) {
			dt.setWidgetVisible(slot.bg, false)
			dt.setWidgetVisible(slot.wordLbl, false)
			dt.setWidgetVisible(slot.pinyinLbl, false)
			dt.setWidgetVisible(slot.weightLbl, false)
			dt.setWidgetVisible(slot.editBtn, false)
			dt.setWidgetVisible(slot.delBtn, false)
			continue
		}
		entryIdx := dt.filtered[fIdx]
		entry := dt.entries[entryIdx]

		dt.setWidgetVisible(slot.bg, true)
		dt.setWidgetVisible(slot.wordLbl, true)
		dt.setWidgetVisible(slot.pinyinLbl, true)
		dt.setWidgetVisible(slot.weightLbl, true)
		dt.setWidgetVisible(slot.editBtn, true)
		dt.setWidgetVisible(slot.delBtn, true)

		switch {
		case entryIdx == dt.editIdx:
			slot.bg.SetBgColor(m.ColorHex("#314228"))
		case i%2 == 1:
			slot.bg.SetBgColor(m.ColorHex("#2c3035"))
		default:
			slot.bg.SetBgColor(m.ColorTransparent)
		}

		slot.wordLbl.SetText(entry.Word)
		slot.pinyinLbl.SetText(entry.Pinyin)
		wLabel := FormatCustomWeightLabel(entry.Weight)
		slot.weightLbl.SetText(wLabel)
		if wLabel == "置顶" || wLabel == "优先" {
			slot.weightLbl.SetColor(accent)
		} else {
			slot.weightLbl.SetColor(muted)
		}
	}
}

func (dt *dictTabState) persistEntries(successMsg string) bool {
	path, err := CustomDictPath()
	if err != nil {
		dt.w.status.SetText("无法定位配置目录: " + err.Error())
		return false
	}
	dt.dictPath = path
	if err := SaveCustomDictEntries(path, dt.entries); err != nil {
		dt.w.status.SetText("保存自定义词典失败: " + err.Error())
		return false
	}
	dt.w.status.SetText(successMsg)
	return true
}

func (dt *dictTabState) hasPendingDraft() bool {
	return dt != nil && strings.TrimSpace(dt.wordInput.Value()) != ""
}

func (dt *dictTabState) submitForm() bool {
	dt.w.composer.commitRawToActive()
	candidate, err := ValidateCustomDictEntry(CustomDictEntry{
		Word:   dt.wordInput.Value(),
		Pinyin: dt.pinyinInput.Value(),
		Weight: dt.weight,
	}, dt.w.composer.dict())
	if err != nil {
		dt.hintLabel.SetColor(m.ColorHex("#e67e73"))
		dt.hintLabel.SetText(err.Error())
		dt.w.status.SetText(err.Error())
		return false
	}

	prevEntries := append([]CustomDictEntry(nil), dt.entries...)
	prevEdit := dt.editIdx
	actionMsg := ""

	if dt.editIdx >= 0 && dt.editIdx < len(dt.entries) {
		// Update existing row and remove any other duplicate (Word, Pinyin).
		next := make([]CustomDictEntry, 0, len(dt.entries))
		for i, e := range dt.entries {
			if i == dt.editIdx {
				next = append(next, candidate)
				continue
			}
			if e.Word == candidate.Word && e.Pinyin == candidate.Pinyin {
				continue
			}
			next = append(next, e)
		}
		dt.entries = next
		actionMsg = fmt.Sprintf("已更新词条「%s」并立即生效", candidate.Word)
	} else {
		// Upsert: update in place if (Word, Pinyin) already exists, else prepend so newest appears first.
		updated := false
		for i := range dt.entries {
			if dt.entries[i].Word == candidate.Word && dt.entries[i].Pinyin == candidate.Pinyin {
				dt.entries[i] = candidate
				updated = true
				break
			}
		}
		if updated {
			actionMsg = fmt.Sprintf("已更新已有词条「%s」并立即生效", candidate.Word)
		} else {
			dt.entries = append([]CustomDictEntry{candidate}, dt.entries...)
			dt.page = 0
			actionMsg = fmt.Sprintf("已添加词条「%s」并立即生效（共 %d 条）", candidate.Word, len(dt.entries))
		}
	}

	if !dt.persistEntries(actionMsg) {
		dt.entries = prevEntries
		dt.editIdx = prevEdit
		return false
	}

	dt.editIdx = -1
	dt.weight = DefaultCustomWordWeight
	dt.wordInput.SetValue("")
	dt.pinyinInput.SetValue("")
	dt.syncFormChrome()
	dt.refreshList()
	dt.syncComposerBar()
	return true
}

func (dt *dictTabState) startEditSlot(slotIdx int) {
	fIdx := dt.page*dictPageRows + slotIdx
	if fIdx < 0 || fIdx >= len(dt.filtered) {
		return
	}
	entryIdx := dt.filtered[fIdx]
	if entryIdx < 0 || entryIdx >= len(dt.entries) {
		return
	}
	dt.w.composer.reset()
	entry := dt.entries[entryIdx]
	dt.editIdx = entryIdx
	dt.weight = entry.Weight
	if dt.weight <= 0 {
		dt.weight = CustomWeightNormal
	}
	dt.wordInput.SetValue(entry.Word)
	dt.pinyinInput.SetValue(entry.Pinyin)
	dt.syncFormChrome()
	dt.refreshList()
	dt.syncComposerBar()
	dt.w.tree.SetFocused(dt.wordInput.ElementID(), true)
}

func (dt *dictTabState) cancelEdit() {
	dt.w.composer.reset()
	dt.editIdx = -1
	dt.weight = DefaultCustomWordWeight
	dt.wordInput.SetValue("")
	dt.pinyinInput.SetValue("")
	dt.syncFormChrome()
	dt.refreshList()
	dt.syncComposerBar()
}

func (dt *dictTabState) deleteSlot(slotIdx int) {
	fIdx := dt.page*dictPageRows + slotIdx
	if fIdx < 0 || fIdx >= len(dt.filtered) {
		return
	}
	entryIdx := dt.filtered[fIdx]
	if entryIdx < 0 || entryIdx >= len(dt.entries) {
		return
	}
	removed := dt.entries[entryIdx]
	prevEntries := append([]CustomDictEntry(nil), dt.entries...)
	dt.entries = append(dt.entries[:entryIdx], dt.entries[entryIdx+1:]...)

	if !dt.persistEntries(fmt.Sprintf("已删除词条「%s」并立即生效（剩余 %d 条）", removed.Word, len(dt.entries))) {
		dt.entries = prevEntries
		return
	}
	if dt.editIdx == entryIdx {
		dt.cancelEdit()
		return
	}
	if dt.editIdx > entryIdx {
		dt.editIdx--
	}
	dt.refreshList()
}
