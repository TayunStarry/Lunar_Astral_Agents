package psyche

import (
	"fmt"
	"regexp"
	"strings"

	"YaraFlow/internal/logger"
)

// Wishes 返回愿望列表，供 WebUI/工具使用。
func (w *Watcher) Wishes(status string, limit int) ([]Wish, error) {
	return w.store.Wishes(status, limit)
}

// WishesJSON 返回结构化愿望列表，供聊天工具 life_status/wish_manage 读取。
func (w *Watcher) WishesJSON(limit int) map[string]any {
	list, err := w.store.Wishes("", limit)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	active := 0
	for _, it := range list {
		if it.Status == "active" {
			active++
		}
	}
	return map[string]any{
		"total":  len(list),
		"active": active,
		"items":  list,
	}
}

// ManageWish 处理 WebUI/本地主人对愿望的操作，来源固定为 user。
func (w *Watcher) ManageWish(action, title string, id int64) (string, error) {
	return w.ManageWishFrom(action, title, id, "user")
}

// ManageWishFrom 处理聊天里用户/群友对愿望的操作；source 区分是谁塞给她的。
func (w *Watcher) ManageWishFrom(action, title string, id int64, source string) (string, error) {
	if !w.Enabled() {
		return "", ErrDisabled
	}
	action = strings.ToLower(strings.TrimSpace(action))
	// 愿望是她自己的长期事；群里/私聊里别人临时托的事走 work_task 做一次，
	// 不能塞进愿望池让推进器反复开轮。
	if src := wishSource(source); (src == "group" || src == "private") && action != "list" {
		return "", fmt.Errorf("我的愿望池只放我自己想做的事；这种事直接让我做一次就行")
	}
	switch action {
	case "list":
		list, err := w.store.Wishes("active", 10)
		if err != nil {
			return "", err
		}
		if len(list) == 0 {
			return "现在没有特别想做成的事。", nil
		}
		var lines []string
		for _, it := range list {
			line := fmt.Sprintf("#%d %s", it.ID, it.Title)
			if p := strings.TrimSpace(it.Progress); p != "" {
				line += "（" + p + "）"
			}
			lines = append(lines, line)
		}
		return "现在想做成的：\n" + strings.Join(lines, "\n"), nil

	case "add", "create":
		title = cleanText(title, 40)
		if title == "" {
			return "", fmt.Errorf("想让我记什么？给我一句话就行")
		}
		id, err := w.store.AddWish(Wish{Title: title, Source: wishSource(source)})
		if err != nil {
			return "", err
		}
		w.addThought("wish", fmt.Sprintf("记住了一件想做的事：%s。", title))
		return fmt.Sprintf("记下了：%s（#%d）", title, id), nil

	case "pause", "resume", "done", "drop":
		if id <= 0 {
			return "", fmt.Errorf("要操作哪一条？给我编号")
		}
		status := map[string]string{"pause": "paused", "resume": "active", "done": "done", "drop": "dropped"}[action]
		if err := w.store.UpdateWish(id, status, ""); err != nil {
			return "", err
		}
		// 人工恢复的愿望重新给满轮次机会：不清零的话，同一个原因会在恢复后的第一轮又立刻停住。
		if action == "resume" {
			if err := w.store.ClearWishBlocker(id); err != nil {
				logger.Sugar.Warnw("[心灵] 恢复愿望时清阻塞计数失败", "wish", id, "error", err)
			}
		}
		return fmt.Sprintf("已把 #%d 标成 %s。", id, statusCN(status)), nil

	case "delete", "remove":
		if id <= 0 {
			return "", fmt.Errorf("要删哪一条？给我编号")
		}
		if err := w.store.DeleteWish(id); err != nil {
			return "", err
		}
		return fmt.Sprintf("已把 #%d 的愿望记录删掉。", id), nil

	default:
		return "", fmt.Errorf("不认识的操作：%s", action)
	}
}

// wishSource 归一愿望来源：self（她自己想的）/ user（本地主人塞的）/
// group（群友塞的）/ private（私聊用户塞的）。
func wishSource(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "self":
		return "self"
	case "group":
		return "group"
	case "private":
		return "private"
	default:
		return "user"
	}
}

func statusCN(status string) string {
	switch status {
	case "active":
		return "在做"
	case "paused":
		return "先放一放"
	case "done":
		return "做完了"
	case "blocked":
		return "卡住了，先停一停"
	case "dropped":
		return "不做了"
	default:
		return status
	}
}

// wishOpNeedsSuccess 判断这个愿望操作是不是"事实声明"，必须等动作真的成功后再提交。
// create/pause/drop 是意图变更，可以当场落库。
func wishOpNeedsSuccess(op *WishOp) bool {
	if op == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(op.Action)) {
	case "done":
		return true
	default:
		return false
	}
}

func (w *Watcher) applyWishOp(op *WishOp, commit bool) int64 {
	if op == nil {
		return 0
	}
	title := cleanText(op.Title, 40)
	switch op.Action {
	case "create":
		// 同一件事换个说法反复"新建"会让愿望池里堆一串同义词。
		// 先和现有未结束的愿望比一下，相似就当成给已有那条补方向。
		if existing := w.findWishForProject(title, op.Detail, op.Direction); existing != nil {
			direction := cleanText(op.Direction, 80)
			if direction != "" && cleanText(existing.Direction, 80) != direction {
				if err := w.store.UpdateWishDirection(existing.ID, direction); err != nil {
					logger.Sugar.Warnw("[心灵] 愿望合并时写方向失败", "error", err, "id", existing.ID)
					return 0
				}
				w.addThought("wish", fmt.Sprintf("「%s」下一轮：%s。", cleanText(existing.Title, 40), direction))
			}
			if existing.Status != "active" {
				_ = w.store.UpdateWish(existing.ID, "active", "")
				_ = w.store.ClearWishBlocker(existing.ID)
			}
			logger.Sugar.Infow("[心灵] 愿望和已有的重复，合并到旧条目",
				"id", existing.ID, "old", existing.Title, "new", title)
			return existing.ID
		}
		id, err := w.store.AddWish(Wish{
			Title: title, Detail: cleanText(op.Detail, 120),
			Direction: cleanText(op.Direction, 80), Source: "self",
		})
		if err != nil {
			logger.Sugar.Warnw("[心灵] 愿望创建失败", "error", err, "title", op.Title)
			return 0
		}
		w.addThought("wish", fmt.Sprintf("我想做成一件事：%s。", title))
		logger.Sugar.Infow("[心灵] 立了一个愿望", "id", id, "title", op.Title)
		return id

	case "direction":
		if op.ID <= 0 {
			return 0
		}
		direction := cleanText(op.Direction, 80)
		if direction == "" {
			logger.Sugar.Debugw("[心灵] 愿望方向为空，跳过", "id", op.ID)
			return 0
		}
		cur, err := w.store.WishByID(op.ID)
		if err != nil || cur == nil {
			logger.Sugar.Warnw("[心灵] 愿望方向更新失败", "error", err, "id", op.ID)
			return 0
		}
		if cleanText(cur.Direction, 80) == direction {
			return op.ID
		}
		if err := w.store.UpdateWishDirection(op.ID, direction); err != nil {
			logger.Sugar.Warnw("[心灵] 愿望方向更新失败", "error", err, "id", op.ID)
			return 0
		}
		w.addThought("wish", fmt.Sprintf("「%s」下一轮：%s。", cleanText(cur.Title, 40), direction))
		return op.ID

	case "done", "pause", "resume", "drop":
		if op.ID <= 0 {
			return 0
		}
		if op.Action == "done" && !commit {
			logger.Sugar.Debugw("[心灵] 动作没落地，不算做完", "id", op.ID)
			return op.ID
		}
		status := map[string]string{"done": "done", "pause": "paused", "resume": "active", "drop": "dropped"}[op.Action]
		title := w.wishTitle(op.ID)
		// 状态操作只改状态，不碰进度：进度是办公结果的回写，不是她随口报的。
		if err := w.store.UpdateWish(op.ID, status, ""); err != nil {
			logger.Sugar.Warnw("[心灵] 愿望状态更新失败", "error", err, "id", op.ID)
			return 0
		}
		switch op.Action {
		case "done":
			w.addThought("reflection", fmt.Sprintf("把「%s」做完了。", title))
		case "pause":
			w.addThought("wish", fmt.Sprintf("「%s」先放一放。", title))
		case "resume":
			// 人工恢复的愿望重新给满轮次机会。
			_ = w.store.ClearWishBlocker(op.ID)
			w.addThought("wish", fmt.Sprintf("接着做「%s」。", title))
		default:
			w.addThought("wish", fmt.Sprintf("「%s」不做了。", title))
		}
		return op.ID
	}
	return 0
}

func (w *Watcher) wishTitle(id int64) string {
	wish, err := w.store.WishByID(id)
	if err != nil || wish == nil {
		return fmt.Sprintf("#%d", id)
	}
	return cleanText(wish.Title, 40)
}

// findWishForProject 判断"这是不是同一个项目的另一部分"。
// 仅看标题不够：同一个 Bot 的"文件操作指南"和"权重原型代码"标题差很远，
// 但 detail/progress 里会共享"情感分析bot""文件操作指南"这类项目实体。
func (w *Watcher) findWishForProject(title, detail, extra string) *Wish {
	if existing := w.findSimilarWish(title); existing != nil {
		return existing
	}
	list, err := w.store.Wishes("", 100)
	if err != nil {
		return nil
	}
	probe := normalizeThought(title + detail + extra)
	if len([]rune(probe)) < 5 {
		return nil
	}
	best := (*Wish)(nil)
	bestLen := 0
	for i := range list {
		if list[i].Status != "active" && list[i].Status != "paused" {
			continue
		}
		corpus := normalizeThought(list[i].Title + list[i].Detail + list[i].Direction + list[i].Progress)
		if n := sharedEntityLen(probe, corpus); n >= 5 && n > bestLen {
			best = &list[i]
			bestLen = n
		}
	}
	return best
}

// sharedEntityLen 返回两个字符串的最长公共子串长度（按 rune）。
// 只用来判断"是不是同一个项目名"，不追求精确。
func sharedEntityLen(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	best := 0
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			if ra[i-1] == rb[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > best {
					best = cur[j]
				}
			} else {
				cur[j] = 0
			}
		}
		prev, cur = cur, prev
		for j := range cur {
			cur[j] = 0
		}
	}
	return best
}

// findSimilarWish 在未结束（active/paused）的愿望里找标题最像的一条。
func (w *Watcher) findSimilarWish(title string) *Wish {
	if strings.TrimSpace(title) == "" {
		return nil
	}
	list, err := w.store.Wishes("", 100)
	if err != nil {
		return nil
	}
	for i := range list {
		if list[i].Status != "active" && list[i].Status != "paused" {
			continue
		}
		if wishTitlesSimilar(list[i].Title, title) {
			return &list[i]
		}
	}
	return nil
}

// wishVersionRe 去掉 V1.0 / v2 这类版本号，避免同一件事因为版本号不同被当成两条。
var wishVersionRe = regexp.MustCompile(`(?i)v\d+(?:\.\d+)*`)

// wishNoiseWords 这些词只是把同一件事换个说法，判断相似前先剔掉。
var wishNoiseWords = []string{
	"开发", "做一个", "一个", "这个", "那个", "的",
	"核心", "功能", "模块", "实现", "插件", "版本", "项目", "系统",
}

// normalizeWishTitle 把标题压成"只剩事情本身"的形式，供相似度比较使用。
func normalizeWishTitle(s string) string {
	s = wishVersionRe.ReplaceAllString(strings.TrimSpace(s), "")
	s = strings.ToLower(s)
	for _, n := range wishNoiseWords {
		s = strings.ReplaceAll(s, n, "")
	}
	return normalizeThought(s)
}

// wishTitlesSimilar 判断两个愿望标题是不是同一件事的不同措辞。
func wishTitlesSimilar(a, b string) bool {
	na, nb := normalizeWishTitle(a), normalizeWishTitle(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	short, long := na, nb
	if len([]rune(short)) > len([]rune(long)) {
		short, long = long, short
	}
	// 短标题完整出现在长标题里（"群消息情感分析bot" ⊂ "qq群消息情感分析与关键词提取bot"）。
	if len([]rune(short)) >= 6 && strings.Contains(long, short) {
		return true
	}
	// 剩下的用字符二元组重合率兜底。
	sa, sb := runeBigrams(na), runeBigrams(nb)
	if len(sa) == 0 || len(sb) == 0 {
		return false
	}
	inter := 0
	for g := range sa {
		if sb[g] {
			inter++
		}
	}
	denom := len(sa)
	if len(sb) < denom {
		denom = len(sb)
	}
	// 剩下的用字符二元组重合率兜底。阈值 0.8：既能把
	// "情感分析bot核心模块"归到"情感分析bot"，又不会把"弹吉他"和"弹钢琴"混成一件。
	return float64(inter)/float64(denom) >= 0.8
}

func runeBigrams(s string) map[string]bool {
	r := []rune(s)
	out := make(map[string]bool, len(r))
	if len(r) < 2 {
		if len(r) == 1 {
			out[s] = true
		}
		return out
	}
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])] = true
	}
	return out
}
