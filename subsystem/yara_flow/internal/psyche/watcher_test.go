package psyche

import (
	"context"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/platform"
)

func TestParseHobbiesFromPersona(t *testing.T) {
	persona := "姓名：语瞳\n爱好：听歌、画画、美食，狂热钻研编程、Bot、API、插件、通信协议\n喜欢：草莓蛋糕"
	got := parseHobbies(persona)
	want := []string{"听歌", "画画", "美食", "狂热钻研编程", "Bot", "API", "插件", "通信协议"}
	if len(got) != len(want) {
		t.Fatalf("parseHobbies = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("parseHobbies[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if got := parseHobbies("没有爱好这一行"); len(got) != 0 {
		t.Fatalf("不该凭空解析出爱好: %+v", got)
	}
}

// 动作被冷却挡住时，必须把"被挡住"写回念头，下一轮思考才知道，而不是只打一条日志。
func TestBlockedThinkActionWritesBackThought(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now().Unix()
	for i := 0; i < defaultConsecutiveFailures; i++ {
		if _, err := st.InsertAct(Act{TS: now, Activity: "file", OK: false, Error: "验收失败"}); err != nil {
			t.Fatal(err)
		}
	}
	w := &Watcher{store: st}
	before := st.Current().NextAutoWatchAt
	w.executeThinkAction(&ThinkAction{Type: "task", Mode: TaskModeWrite, Query: "改测试"}, false)

	list, err := st.Thoughts(10)
	if err != nil || len(list) == 0 {
		t.Fatalf("应写回一条被挡住的念头: n=%d err=%v", len(list), err)
	}
	if list[0].Kind != "activity_blocked" || !strings.Contains(list[0].Content, "写文件") {
		t.Fatalf("最近的念头应是 activity_blocked 且点明写文件，got %+v", list[0])
	}
	if st.Current().NextAutoWatchAt <= before {
		t.Fatalf("自动触发被挡住后，下一次自动唤醒应推后: before=%d after=%d", before, st.Current().NextAutoWatchAt)
	}
}

// 手动触发被挡住时同样写回念头，但不能改自动唤醒节奏。
func TestBlockedManualThinkDoesNotDeferAutoWatch(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now().Unix()
	for i := 0; i < defaultConsecutiveFailures; i++ {
		if _, err := st.InsertAct(Act{TS: now, Activity: "file", OK: false, Error: "验收失败"}); err != nil {
			t.Fatal(err)
		}
	}
	w := &Watcher{store: st}
	before := st.Current().NextAutoWatchAt
	w.executeThinkAction(&ThinkAction{Type: "task", Mode: TaskModeWrite, Query: "改测试"}, true)

	list, _ := st.Thoughts(10)
	if len(list) == 0 || list[0].Kind != "activity_blocked" {
		t.Fatalf("手动被挡住也要写回念头，got %+v", list)
	}
	if st.Current().NextAutoWatchAt != before {
		t.Fatalf("手动触发不该推后自动唤醒: before=%d after=%d", before, st.Current().NextAutoWatchAt)
	}
}

// exe 和图片进待看没有意义：前者不能跑，后者聊天预处理已经描述过。
func TestSkipSharedFile(t *testing.T) {
	for _, name := range []string{"a.exe", "setup.msi", "run.bat", "截图.PNG", "photo.jpeg", "https://x/y/installer.exe?x=1"} {
		if !skipSharedFile(name) {
			t.Errorf("%s 应被跳过", name)
		}
	}
	for _, name := range []string{"a.zip", "notes.md", "data.json", "https://x/y/a.zip"} {
		if skipSharedFile(name) {
			t.Errorf("%s 不该被跳过", name)
		}
	}
}

func TestEnqueueTaskRejectsExplicitPausedWish(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{Title: "情感分析Bot项目"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateWish(id, "paused", "暂不推进"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}, taskCh: make(chan int64, 1)}
	_, err = w.EnqueueTask(TaskSpec{
		Origin: TaskOriginPsyche,
		Goal:   "读测试文件",
		Brief: TaskBrief{
			Objective: "读测试文件",
			Mode:      TaskModeRead,
			DoneWhen:  []string{"读完后给出结论"},
		},
		WishID: id,
		Auto:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "暂停") {
		t.Fatalf("显式填写 paused 愿望应被拒，got err=%v", err)
	}
	if list, _ := st.Tasks("", 10); len(list) != 0 {
		t.Fatalf("paused 愿望不该创建任务: %+v", list)
	}
}

func TestEnqueueTaskRejectsAutoAttachedPausedWish(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{Title: "情感分析Bot项目"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateWish(id, "paused", "暂不推进"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}, taskCh: make(chan int64, 1)}
	_, err = w.EnqueueTask(TaskSpec{
		Origin: TaskOriginPsyche,
		Goal:   "只读查看情感分析Bot项目的测试文件",
		Brief: TaskBrief{
			Objective: "只读查看情感分析Bot项目的测试文件",
			Mode:      TaskModeRead,
			DoneWhen:  []string{"读完后给出结论"},
		},
		Auto: true,
	})
	if err == nil || !strings.Contains(err.Error(), "暂停") {
		t.Fatalf("自动挂接 paused 愿望也应被拒，got err=%v", err)
	}
	if list, _ := st.Tasks("", 10); len(list) != 0 {
		t.Fatalf("自动挂接 paused 愿望不该创建任务: %+v", list)
	}
}

func TestEnqueueTaskAllowsAutoAttachedActiveWish(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{Title: "情感分析Bot项目"})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}, taskCh: make(chan int64, 1)}
	taskID, err := w.EnqueueTask(TaskSpec{
		Origin: TaskOriginPsyche,
		Goal:   "只读查看情感分析Bot项目的测试文件",
		Brief: TaskBrief{
			Objective: "只读查看情感分析Bot项目的测试文件",
			Mode:      TaskModeRead,
			DoneWhen:  []string{"读完后给出结论"},
		},
		Auto: true,
	})
	if err != nil {
		t.Fatalf("active 愿望应正常入队，got err=%v", err)
	}
	task, err := st.TaskByID(taskID)
	if err != nil || task == nil {
		t.Fatalf("任务应已创建: id=%d err=%v", taskID, err)
	}
	if task.WishID != id {
		t.Fatalf("任务应自动挂到 active 愿望 #%d，got %d", id, task.WishID)
	}
}

func TestIngestIgnoresOwnTaskFailureZip(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}}
	w.ingestStimulus(platform.Message{
		HasFileShare: true, FileShareName: "未完成-代写作业：题目仍未提供，已备好催题回复.zip",
		FileShareID: "1", FileShareURL: "https://example.com/a.zip",
		GroupID: "g1", SenderID: "u1", SenderName: "筽兽",
	})
	if list, _ := st.Stimuli("pending", 10); len(list) != 0 {
		t.Fatalf("自己的任务失败包不该进待看: %+v", list)
	}
	w.ingestStimulus(platform.Message{
		HasFileShare: true, FileShareName: "别人分享的资料.zip",
		FileShareID: "2", FileShareURL: "https://example.com/b.zip",
		GroupID: "g1", SenderID: "u2", SenderName: "朋友",
	})
	if list, _ := st.Stimuli("pending", 10); len(list) != 1 {
		t.Fatalf("普通文件仍应进待看: %+v", list)
	}
}

func TestMarkStimulusReadRemovesPending(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	if _, err := st.AddStimulus(Stimulus{
		Kind: "web_link", RefID: "https://yuebai.yoga/", URL: "https://yuebai.yoga/",
		Context: "月白清风发的网站", GroupID: "g1",
	}); err != nil {
		t.Fatal(err)
	}

	// 自主读网页成功后会走这里：同一条链接不能一直留在"还没看的"里反复被打开。
	w.markStimulusRead("https://yuebai.yoga/")

	pending, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("读过的网站应移出待看，仍有 %d 条: %+v", len(pending), pending)
	}
	opened, err := st.Stimuli("opened", 10)
	if err != nil || len(opened) != 1 {
		t.Fatalf("应标记成 opened: %d %v", len(opened), err)
	}
}

func TestIngestStimulus(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}

	w.ingestStimulus(platform.Message{
		Content:    "看这个 好奇害死猫 https://www.bilibili.com/video/BV1Qpa86DErX?spm_id_from=333",
		SenderID:   "u1",
		SenderName: "小 A",
		GroupID:    "g1",
	})
	w.ingestStimulus(platform.Message{
		Content:    "同一个视频 https://www.bilibili.com/video/BV1Qpa86DErX",
		SenderID:   "u2",
		SenderName: "小 B",
		GroupID:    "g2",
	})

	list, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("duplicate BV should be deduped, got %d", len(list))
	}
	if list[0].RefID != "BV1Qpa86DErX" || list[0].GroupID != "g1" {
		t.Fatalf("unexpected stimulus: %+v", list[0])
	}
}

func TestResolveWatchTargetFromStimulus(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.ingestStimulus(platform.Message{
		Content:    "[小程序] 哔哩哔哩: 智人危机--肥鱼拿我手机网购肥鱼玩偶\nhttps://b23.tv/MHtKMxW?share_source=qq",
		SenderName: "小 A",
		SenderID:   "u1",
		GroupID:    "g1",
	})

	list, _ := st.Stimuli("pending", 10)
	if len(list) != 1 {
		t.Fatalf("卡片里的 b23 链接应入队，got %d", len(list))
	}
	if list[0].URL != "https://b23.tv/MHtKMxW" {
		t.Fatalf("应存下短链本身: %+v", list[0])
	}

	got := w.resolveWatchTarget("小 A：[小程序] 哔哩哔哩: 智人危机")
	if got != "https://b23.tv/MHtKMxW" {
		t.Fatalf("应回查到待看里的真实链接，got %q", got)
	}
	if got := w.resolveWatchTarget("BV1Qpa86DErX"); got != "BV1Qpa86DErX" {
		t.Fatalf("BV 号应原样返回，got %q", got)
	}
}

func TestIngestWebLink(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.ingestStimulus(platform.Message{
		Content:    "这篇挺有意思 https://example.com/article?id=1",
		SenderID:   "u1",
		SenderName: "小 A",
		GroupID:    "g1",
	})
	list, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Kind != "web_link" || list[0].URL == "" {
		t.Fatalf("unexpected web link stimulus: %+v", list)
	}
}

func TestIsSafeWebURL(t *testing.T) {
	ok := []string{
		"https://example.com/a",
		"http://www.bilibili.com/read/cv123",
	}
	for _, u := range ok {
		if !isSafeWebURL(u) {
			t.Fatalf("%q should be safe", u)
		}
	}
	bad := []string{
		"file:///C:/Windows/win.ini",
		"http://localhost:8080/admin",
		"http://127.0.0.1/",
		"http://192.168.1.1/",
		"http://10.0.0.5/",
		"https://example.com/a.zip",
		"https://example.com/pic.jpg",
	}
	for _, u := range bad {
		if isSafeWebURL(u) {
			t.Fatalf("%q should be rejected", u)
		}
	}
}

func TestReadWebStoresDetail(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"summary":"网页讲了三个要点。","feeling":"有点意思","tags":["科技"],"key_points":["要点一","要点二"]}`}
	w := &Watcher{
		store: st,
		sum:   NewSummarizer(f),
		webReader: func(string) (string, error) {
			return "一篇文章的标题\n这里是网页正文内容。", nil
		},
	}

	res, err := w.ReadWeb(context.Background(), "https://example.com/article")
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Title == "" || res.Summary == "" || len(res.KeyPoints) != 2 {
		t.Fatalf("unexpected web result: %+v", res)
	}

	details, err := st.RecentDetails(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(details) != 1 || details[0].Activity != "web" {
		t.Fatalf("web detail not stored: %+v", details)
	}
	if details[0].Summary == "" || len(details[0].KeyPoints) != 2 {
		t.Fatalf("web detail missing summary/points: %+v", details[0])
	}
}

func TestScanInterestRecordsItems(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"items":[{"kind":"topic","content":"原神","why":"最近在玩"},{"kind":"bilibili_link","content":"https://www.bilibili.com/video/BV1Qpa86DErX","why":"群友发的"}]}`}
	w := &Watcher{
		store:            st,
		interestReviewer: NewInterestReviewer(f),
		recentByGroup:    map[string]*groupChat{},
	}
	w.recentByGroup["g1"] = &groupChat{
		Name:   "测试群",
		LastAt: time.Now().Unix(),
		Msgs: []platform.Message{
			{SenderName: "小A", Content: "最近原神新版本挺有意思"},
			{SenderName: "小B", Content: "https://www.bilibili.com/video/BV1Qpa86DErX"},
			{SenderName: "小A", Content: "确实"},
		},
	}

	recorded, err := w.ScanInterest("g1")
	if err != nil {
		t.Fatal(err)
	}
	if len(recorded) != 2 {
		t.Fatalf("expected 2 recorded items, got %v", recorded)
	}

	list, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 stimuli, got %d", len(list))
	}
	kinds := map[string]bool{}
	for _, s := range list {
		if s.Source != "interest" {
			t.Fatalf("source should be interest: %+v", s)
		}
		kinds[s.Kind] = true
	}
	if !kinds["topic"] || !kinds["bilibili_link"] {
		t.Fatalf("unexpected kinds: %+v", kinds)
	}

	// 冷却期内再扫一次不会重复调用/记录
	again, err := w.ScanInterest("g1")
	if err != nil || len(again) != 0 {
		t.Fatalf("cooldown should skip, got %v err=%v", again, err)
	}
}

func TestSearchWebStoresDetail(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"summary":"查到原神新版本的消息。","feeling":"还挺期待的","tags":["游戏"],"key_points":["新版本上线","有新角色"]}`}
	w := &Watcher{
		store: st,
		sum:   NewSummarizer(f),
		webSearcher: func(context.Context, string) (string, error) {
			return "1. 原神新版本公告\n   新角色上线", nil
		},
	}

	res, err := w.SearchWeb(context.Background(), "原神")
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Query != "原神" || res.Summary == "" || len(res.KeyPoints) != 2 {
		t.Fatalf("unexpected search result: %+v", res)
	}

	details, err := st.RecentDetails(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(details) != 1 || details[0].Activity != "web_search" || details[0].Summary == "" {
		t.Fatalf("search detail not stored: %+v", details)
	}
}

func TestIngestShortLink(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.ingestStimulus(platform.Message{
		Content:    "https://b23.tv/abc123",
		SenderID:   "u1",
		SenderName: "小 A",
		GroupID:    "g1",
	})
	list, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].URL != "https://b23.tv/abc123" {
		t.Fatalf("unexpected short link stimulus: %+v", list)
	}
}

// 办公池为空时主程序会传 nil：这里要能安全关闭，后续办公入口都返回"办公未启用"。
func TestSetWorkRunnerNilDisablesOffice(t *testing.T) {
	w := &Watcher{}
	w.SetWorkRunner(nil, nil)
	if w.workRunner != nil {
		t.Fatalf("nil runner 应保持为 nil")
	}
	w.SetRecentMessages(func(limit int, since int64, keyword string) ([]RecentMessage, error) {
		return nil, nil
	})
	if w.workRunner != nil {
		t.Fatalf("关闭办公后 SetRecentMessages 不该凭空造出 runner")
	}
}
