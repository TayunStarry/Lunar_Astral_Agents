package console

import "strings"

// ==== 侧边导航栏（nav rail）====
//
// 主菜单层已删除：启动即进入详情页，左侧目录成为唯一导航。
// 两条刻意取舍：
//   - 窄终端（<navShowFrom）收起侧栏，避免把内容区挤到不可用；
//   - 条目一律来自 menuItems（快捷键、标题、分组、目标屏都在那张表里），
//     侧栏因此不会与帮助页、数字直达漂移。
//
// 侧栏不画自己的外框：它嵌在外框里，右侧用一条竖线分隔（见 layout.go 的 frame.render）。

const (
	// navShowFrom 显示侧栏所需的最小终端列数：再窄就只剩内容区了
	navShowFrom = 96
	// navWidthMin / navWidthMax 侧栏宽度的收敛区间
	navWidthMin = 18
	navWidthMax = 26
	// navMinHeight 侧栏至少需要的高度（分组标题 + 若干条目）
	navMinHeight = 10
)

// 侧栏列宽（名称列定宽，快捷键标记才会落在同一列）
const (
	navCursorW = 2 // 光标位（▸ 或两个空格）
	navGapW    = 2 // 名称与快捷键标记之间的间隔
	navPadW    = 2 // 右侧留白（贴住分隔线会显得挤）
)

// navRow 侧栏的一行：idx>=0 指向 menuItems，idx<0 表示分组标题（group 有效）
type navRow struct {
	idx   int
	group string
}

// navVisible 当前是否显示侧栏。主菜单层已删除，侧栏是唯一目录，
// 只有帮助页和过窄/过矮终端才收起。
func (m appModel) navVisible() bool {
	if m.help {
		return false
	}
	if m.width < navShowFrom || m.height < navMinHeight {
		return false
	}
	return len(menuItems) > 0
}

// navKeyWidth 快捷键标记列宽（[0] / [X] 同宽，但按最长标记计算以兼容多字符键）
func navKeyWidth() int {
	keyW := 0
	for _, it := range menuItems {
		keyW = maxInt(keyW, dispWidth("["+it.key+"]"))
	}
	return keyW
}

// navLabelWidth 名称列宽：按最长条目名算，实际渲染时再由侧栏总宽收敛
func navLabelWidth() int {
	labelW := 0
	for _, it := range menuItems {
		labelW = maxInt(labelW, dispWidth(it.title))
	}
	return labelW
}

// navWidth 侧栏宽度：光标 + 名称列 + 间隔 + 快捷键标记 + 右侧留白，收敛在 [navWidthMin, navWidthMax]
func navWidth() int {
	return clampInt(navCursorW+navLabelWidth()+navGapW+navKeyWidth()+navPadW, navWidthMin, navWidthMax)
}

// navRows 侧栏行表：组首插入分组标题（顺序 = menuItems 顺序）
func navRows() []navRow {
	rows := make([]navRow, 0, len(menuItems)+4)
	for i, it := range menuItems {
		if i == 0 || menuItems[i-1].group != it.group {
			rows = append(rows, navRow{idx: -1, group: it.group})
		}
		rows = append(rows, navRow{idx: i})
	}
	return rows
}

// menuIndexOf 目标屏在侧栏条目表里的下标（未命中返回 -1）
func menuIndexOf(id screenID) int {
	for i, it := range menuItems {
		if it.screen == id && id != screenMenu {
			return i
		}
	}
	return -1
}

// screenGroup 当前屏所属分组（面包屑用）
func (m appModel) screenGroup() string {
	if i := menuIndexOf(m.screen); i >= 0 {
		return menuItems[i].group
	}
	return ""
}

// navLines 渲染恰好 h 行的侧栏内容。
func (m appModel) navLines(w, h int) []string {
	if w <= 0 || h <= 0 {
		return nil
	}
	head := newRow(w, false).
		L(" ", faintStyle.Render(truncTo("导航", w-2))).
		String()

	out := make([]string, 0, h)
	out = append(out, head)
	avail := h - len(out)
	if avail <= 0 {
		return fitLines(out, h)
	}

	rows := navRows()
	cur := 0
	for i, r := range rows {
		if r.idx >= 0 && menuIndexOf(m.screen) == r.idx {
			cur = i
			break
		}
	}
	top := 0
	if len(rows) > avail {
		top = clampInt(cur-avail/2, 0, len(rows)-avail)
	}
	for i := top; i < len(rows) && i < top+avail; i++ {
		out = append(out, m.navRowLine(w, rows[i]))
	}
	return fitLines(out, h)
}

// navRowLine 单行侧栏：分组标题 / 普通条目 / 当前屏（整行反白）。
//
// 名称列宽度固定（由侧栏总宽推算），因此 [0]…[X] 始终落在同一列；
// 之前把快捷键标记交给行末右对齐，标题长短不同时标记与名称的间距忽大忽小，
// 看起来像「编号缩进不齐」。
func (m appModel) navRowLine(w int, row navRow) string {
	if row.idx < 0 {
		return newRow(w, false).
			L(" ", navGroupStyle.Render(truncTo(row.group, maxInt(4, w-2)))).
			String()
	}
	it := menuItems[row.idx]
	active := it.screen == m.screen && it.screen != screenMenu

	labelW := maxInt(4, w-navCursorW-navGapW-navKeyWidth()-navPadW)

	cursor := "  "
	label := navItemStyle.Render(fitWidth(it.title, labelW))
	key := navKeyStyle.Render("[" + it.key + "]")
	if active {
		// 选中行交给 rowBuilder 逐片段上底色：名称用反白前景，快捷键标记保留可读灰
		cursor = cursorStyle.Render("▸ ")
		label = fitWidth(it.title, labelW)
		key = selDimStyle.Render("[" + it.key + "]")
	}
	pad := w - navCursorW - labelW - navGapW - dispWidth(key)
	return newRow(w, active).
		L(cursor, label, strings.Repeat(" ", navGapW), key, strings.Repeat(" ", maxInt(0, pad))).
		String()
}

// navigableScreens 可用 [ / ] 顺序切换的屏幕（= 侧栏顺序，末项「退出」不在其中）
func navigableScreens() []screenID {
	out := make([]screenID, 0, len(menuItems))
	for _, it := range menuItems {
		if it.screen == screenMenu {
			continue // 退出程序的哨兵
		}
		out = append(out, it.screen)
	}
	return out
}
