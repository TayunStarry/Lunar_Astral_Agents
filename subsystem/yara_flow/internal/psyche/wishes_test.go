package psyche

import (
	"strings"
	"testing"
)

func TestFindWishForProjectMatchesDifferentParts(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{
		Title:  "情感分析Bot的文件操作指南草稿",
		Detail: "把情感分析Bot在文件读写、路径管理和数据持久化上的底层逻辑梳理成文档。",
		Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	// 标题完全不同，但 detail 里共享“文件操作指南”这个项目实体。
	got := w.findWishForProject(
		"把情感Bot伪代码啃成能跑的真代码",
		"权重框架和文件操作指南都定稿了，下一步真正动手实现。",
		"",
	)
	if got == nil || got.ID != id {
		t.Fatalf("同一个项目的不同部分应归到同一愿望，got %+v", got)
	}
	// 真正不同的项目不能被硬合并。
	if got := w.findWishForProject("做一个记账工具", "记录每日支出和预算", ""); got != nil {
		t.Fatalf("无关项目不该合并，got %+v", got)
	}
}

func TestWishStoreAndCap(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < maxActiveWishes+1; i++ {
		id, err := st.AddWish(Wish{Title: "愿望"})
		if err != nil || id == 0 {
			t.Fatalf("新增愿望失败: %v", err)
		}
	}
	active, err := st.ActiveWishes(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != maxActiveWishes {
		t.Fatalf("active 应封顶 %d，got %d", maxActiveWishes, len(active))
	}
	all, _ := st.Wishes("", 20)
	if len(all) != maxActiveWishes+1 {
		t.Fatalf("总数不对: %d", len(all))
	}
	paused, _ := st.Wishes("paused", 10)
	if len(paused) != 1 {
		t.Fatalf("超过上限时应暂停最旧的一条，paused=%d", len(paused))
	}
	got, err := st.WishByID(active[0].ID)
	if err != nil || got.Title != "愿望" {
		t.Fatalf("按 ID 读取失败: %v", err)
	}
	if err := st.UpdateWish(active[0].ID, "done", "做完了"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.WishByID(active[0].ID)
	if got.Status != "done" || got.Progress != "做完了" {
		t.Fatalf("更新没生效: %+v", got)
	}
}

// 群里/私聊临时托的事不能塞进愿望池：否则推进器会把它当成长期愿望反复开轮。
func TestManageWishFromRejectsExternalAdd(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	if _, err := w.ManageWishFrom("add", "群里让我做的周末策划", 0, "group"); err == nil {
		t.Fatal("群友塞愿望应被拒绝")
	}
	if _, err := w.ManageWishFrom("add", "私聊让我做的周末策划", 0, "private"); err == nil {
		t.Fatal("私聊塞愿望应被拒绝")
	}
	if list, _ := st.Wishes("", 10); len(list) != 0 {
		t.Fatalf("被拒绝后愿望池应为空: %+v", list)
	}
	if _, err := w.ManageWishFrom("add", "我想把闪光档案写完", 0, "user"); err != nil {
		t.Fatalf("本地主人仍应能记愿望: %v", err)
	}
	if _, err := w.ManageWishFrom("list", "", 0, "group"); err != nil {
		t.Fatalf("群里查看愿望列表应允许: %v", err)
	}
}

func TestPauseDoesNotOverwriteProgressOrDirection(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{
		Title:     "情感分析Bot项目",
		Status:    "active",
		Progress:  "实测 18/19 通过，只剩一条失败",
		Direction: "先修那条失败用例",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	// 暂停只改状态：进度是办公结果回写的，方向是下一轮才用，都不该被顺手覆盖。
	w.applyWishOp(&WishOp{Action: "pause", ID: id}, true)
	got, err := st.WishByID(id)
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != "paused" {
		t.Fatalf("pause 没生效: %+v", got)
	}
	if got.Progress != "实测 18/19 通过，只剩一条失败" || got.Direction != "先修那条失败用例" {
		t.Fatalf("暂停不该改进度或方向: %+v", got)
	}
}

func TestManageWish(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}

	msg, err := w.ManageWish("add", "写一篇关于夏天的短篇", 0)
	if err != nil || !strings.Contains(msg, "写一篇") {
		t.Fatalf("add 失败: %v %q", err, msg)
	}
	msg, err = w.ManageWish("list", "", 0)
	if err != nil || !strings.Contains(msg, "写一篇") {
		t.Fatalf("list 失败: %v %q", err, msg)
	}
	list, _ := st.ActiveWishes(5)
	if len(list) != 1 {
		t.Fatalf("应有 1 条 active，got %d", len(list))
	}
	id := list[0].ID
	if _, err := w.ManageWish("pause", "", id); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.WishByID(id); got.Status != "paused" {
		t.Fatalf("pause 没生效: %+v", got)
	}
	if _, err := w.ManageWish("resume", "", id); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.WishByID(id); got.Status != "active" {
		t.Fatalf("resume 没生效: %+v", got)
	}
	if _, err := w.ManageWish("done", "", id); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.WishByID(id); got.Status != "done" {
		t.Fatalf("done 没生效: %+v", got)
	}
}

// 来源标签要能区分她自己/本地主人/群友/私聊；外部来源现在只允许查看，不允许新建。
func TestWishSourceLabels(t *testing.T) {
	for in, want := range map[string]string{
		"self": "self", "user": "user", "group": "group", "private": "private", "": "user",
	} {
		if got := wishSource(in); got != want {
			t.Errorf("wishSource(%q)=%q，期望 %q", in, got, want)
		}
	}
}

func TestManageWishDeleteOnlyFinished(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, err := st.AddWish(Wish{Title: "重复的愿望"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.ManageWish("delete", "", id); err == nil {
		t.Fatal("active 愿望不该允许直接删")
	}
	if _, err := w.ManageWish("drop", "", id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ManageWish("delete", "", id); err != nil {
		t.Fatal(err)
	}
	if got, err := st.WishByID(id); err == nil || got != nil {
		t.Fatalf("删除后不该还能读到: %+v %v", got, err)
	}
}

func TestWishDirectionUpdatesOnce(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, err := st.AddWish(Wish{Title: "整理情绪关键词映射"})
	if err != nil {
		t.Fatal(err)
	}

	// 空方向不写库、也不冒念头。
	w.applyWishOp(&WishOp{Action: "direction", ID: id, Direction: "  "}, true)
	if got, _ := st.WishByID(id); got.Direction != "" {
		t.Fatalf("空方向不该落库: %+v", got)
	}
	if list, _ := st.Thoughts(10); len(list) != 0 {
		t.Fatalf("空方向不该写念头: %+v", list)
	}

	w.applyWishOp(&WishOp{Action: "direction", ID: id, Direction: "先读测试文件定位失败断言"}, true)
	got, _ := st.WishByID(id)
	if got.Direction != "先读测试文件定位失败断言" {
		t.Fatalf("方向没写进去: %+v", got)
	}
	// 方向不是进度：进度仍然只由办公结果回写。
	if got.Progress != "" {
		t.Fatalf("写方向不该改进度: %+v", got)
	}
	list, _ := st.Thoughts(10)
	if len(list) != 1 || !strings.Contains(list[0].Content, "整理情绪关键词映射") {
		t.Fatalf("方向应写一条念头并带标题: %+v", list)
	}

	// 同一个方向重复上报，不再写第二遍。
	w.applyWishOp(&WishOp{Action: "direction", ID: id, Direction: "先读测试文件定位失败断言"}, true)
	if list, _ := st.Thoughts(10); len(list) != 1 {
		t.Fatalf("重复方向不该再写念头: %+v", list)
	}
}

func TestWishDoneSkippedWhenActionBlocked(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, err := st.AddWish(Wish{Title: "把白名单用例修到绿"})
	if err != nil {
		t.Fatal(err)
	}
	// 动作没落地时，模型说"做完了"也不能把愿望标成完成。
	w.applyWishOp(&WishOp{Action: "done", ID: id}, false)
	got, _ := st.WishByID(id)
	if got.Status != "active" {
		t.Fatalf("动作没落地不该标完成: %+v", got)
	}
	w.applyWishOp(&WishOp{Action: "done", ID: id}, true)
	got, _ = st.WishByID(id)
	if got.Status != "done" {
		t.Fatalf("动作落地后应能标完成: %+v", got)
	}
}

func TestWishTitlesSimilar(t *testing.T) {
	same := [][2]string{
		{"开发一个QQ群消息情感分析与关键词提取Bot插件", "情感分析Bot V1.0 核心模块"},
		{"群消息情感分析Bot V1.0", "情感分析Bot V1.0核心功能模块"},
		{"情感分析Bot v1.0 核心模块", "情感分析bot核心功能模块实现"},
	}
	for _, p := range same {
		if !wishTitlesSimilar(p[0], p[1]) {
			t.Fatalf("应判为同一件事: %q / %q", p[0], p[1])
		}
	}
	diff := [][2]string{
		{"学会弹一首完整的吉他曲", "把房间重新收拾一遍"},
		{"写一个网页爬虫", "写一篇夏天的小说"},
		{"学会弹一首完整的吉他曲", "学会弹一首完整的钢琴曲"},
	}
	for _, p := range diff {
		if wishTitlesSimilar(p[0], p[1]) {
			t.Fatalf("不该合并: %q / %q", p[0], p[1])
		}
	}
}

func TestWishCreateMergesInsteadOfDuplicating(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}

	first, err := st.AddWish(Wish{Title: "开发一个QQ群消息情感分析与关键词提取Bot插件"})
	if err != nil {
		t.Fatal(err)
	}
	w.applyWishOp(&WishOp{
		Action:    "create",
		Title:     "情感分析Bot V1.0 核心模块",
		Detail:    "从伪代码到实际代码的转化阶段",
		Direction: "先把权重函数按伪代码落地",
	}, true)

	list, _ := st.Wishes("", 20)
	if len(list) != 1 {
		t.Fatalf("同一件事不该新建愿望，got %d: %+v", len(list), list)
	}
	got, _ := st.WishByID(first)
	if got.Status != "active" {
		t.Fatalf("合并后应保持 active: %+v", got)
	}
	if !strings.Contains(got.Direction, "权重函数") {
		t.Fatalf("合并时新的方向应写进愿望: %+v", got)
	}
	thoughts, _ := st.Thoughts(10)
	if len(thoughts) != 1 || !strings.Contains(thoughts[0].Content, "下一轮") {
		t.Fatalf("合并应写一条方向念头: %+v", thoughts)
	}
}

func TestParseThinkWish(t *testing.T) {
	res, ok := parseThinkJSON(`{"thoughts":["想学吉他"],"wish":{"action":"create","title":"学会弹一首完整的曲子","detail":"先从和弦开始"}}`)
	if !ok || res.Wish == nil {
		t.Fatalf("应解析出 create 愿望: %+v", res)
	}
	if res.Wish.Title == "" {
		t.Fatal("标题不能为空")
	}

	res, ok = parseThinkJSON(`{"thoughts":["x"],"wish":{"action":"done","id":3,"progress":"收尾了"}}`)
	if !ok || res.Wish == nil || res.Wish.ID != 3 {
		t.Fatalf("应解析出 done 操作: %+v", res)
	}

	if res, ok := parseThinkJSON(`{"thoughts":["x"],"wish":{"action":"progress"}}`); ok && res.Wish != nil {
		t.Fatal("没有 id 的 progress 应被丢弃")
	}
}
