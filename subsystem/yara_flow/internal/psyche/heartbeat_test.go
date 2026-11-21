package psyche

import (
	"context"
	"testing"
	"time"
)

func TestInSleepWindow(t *testing.T) {
	start, end := "23:30", "07:30"
	loc := time.Local
	if !inSleepWindow(time.Date(2026, 10, 24, 23, 45, 0, 0, loc), start, end) {
		t.Fatal("23:45 should be in sleep window")
	}
	if !inSleepWindow(time.Date(2026, 10, 24, 3, 0, 0, 0, loc), start, end) {
		t.Fatal("03:00 should be in sleep window")
	}
	if inSleepWindow(time.Date(2026, 10, 24, 12, 0, 0, 0, loc), start, end) {
		t.Fatal("12:00 should not be in sleep window")
	}
}

func TestChatFeedbackCappedPerHour(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	if err := st.SaveDrives(0.5, 0.5, 0.5, 0.5, 0.5, now.Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	for i := 0; i < 50; i++ {
		w.NoteChatFeedback("g1", true)
	}
	cur := st.Current()
	// 每小时社交最多被满足 0.20、表达 0.10、无聊 0.10，热闹的群不会把驱力压到 0。
	if cur.Social < 0.29 || cur.Social > 0.31 {
		t.Fatalf("社交应被小时上限截住，got %f", cur.Social)
	}
	if cur.Expression < 0.39 || cur.Expression > 0.41 {
		t.Fatalf("表达应被小时上限截住，got %f", cur.Expression)
	}
	if cur.Boredom < 0.39 || cur.Boredom > 0.41 {
		t.Fatalf("无聊应被小时上限截住，got %f", cur.Boredom)
	}
}

func TestChatFeedbackSkippedWhileSleeping(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	if err := st.SaveDrives(0.6, 0.6, 0.6, 0.6, 0.6, now.Unix(), true, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.NoteChatFeedback("g1", true)
	cur := st.Current()
	if cur.Social != 0.6 || cur.Expression != 0.6 || cur.Boredom != 0.6 {
		t.Fatalf("睡眠时驱力冻结，不该被聊天满足继续扣低: %+v", cur)
	}
}

func TestTickAtAwake(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Date(2026, 10, 24, 15, 0, 0, 0, time.Local)
	if err := st.SaveDrives(0.8, 0.2, 0.5, 0.3, 0.3, now.Add(-time.Hour).Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.TickAt(now)

	cur := st.Current()
	if cur.Boredom <= 0.2 {
		t.Fatalf("boredom should increase, got %f", cur.Boredom)
	}
	// 没在做事时，身体会自己慢慢缓过来。
	if cur.Energy <= 0.8 {
		t.Fatalf("idle energy should recover, got %f", cur.Energy)
	}
	if cur.LastTick != now.Unix() {
		t.Fatalf("last tick = %d, want %d", cur.LastTick, now.Unix())
	}
}

func TestTickAtSleepFreezesDrives(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Date(2026, 10, 24, 2, 0, 0, 0, time.Local)
	if err := st.SaveDrives(0.4, 0.2, 0.5, 0.3, 0.3, now.Add(-time.Hour).Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, sleepEnabled: true, sleepStart: "23:30", sleepEnd: "07:30"}
	w.TickAt(now)

	cur := st.Current()
	if cur.Boredom != 0.2 || cur.Curiosity != 0.5 || cur.Social != 0.3 || cur.Expression != 0.3 {
		t.Fatalf("drives should freeze while sleeping: %+v", cur)
	}
	if cur.Energy <= 0.4 {
		t.Fatalf("energy should recover while sleeping, got %f", cur.Energy)
	}
	if !cur.Sleeping {
		t.Fatal("sleeping flag should be true")
	}
}

func TestTickAtSleepDisabledStaysAwake(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Date(2026, 10, 24, 2, 0, 0, 0, time.Local)
	if err := st.SaveDrives(0.4, 0.2, 0.5, 0.3, 0.3, now.Add(-time.Hour).Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, sleepEnabled: false, sleepStart: "23:30", sleepEnd: "07:30"}
	w.TickAt(now)

	cur := st.Current()
	if cur.Sleeping {
		t.Fatal("sleeping should be false when sleep is disabled")
	}
	if cur.Boredom <= 0.2 {
		t.Fatalf("boredom should still grow at night when sleep is disabled: %f", cur.Boredom)
	}
}

func TestSpeakWantedBySocialDrive(t *testing.T) {
	w := &Watcher{speakExpressionLimit: 0.75}
	// 表达欲不高、社交欲够了：没什么非说不可的事，但就是想找人说句话，也该开口。
	if !w.speakWanted(State{Expression: 0.2, Social: 0.8}) {
		t.Fatal("社交欲到阈值就应该想开口")
	}
	if w.speakWanted(State{Expression: 0.2, Social: 0.4}) {
		t.Fatal("两根驱力都不到阈值时不该开口")
	}
	if !w.speakWanted(State{Expression: 0.8, Social: 0.1}) {
		t.Fatal("表达欲到阈值仍然应该想开口")
	}
}

func TestNoteChatFeedbackLowersDrives(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	if err := st.SaveDrives(0.5, 0.6, 0.5, 0.8, 0.8, now.Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.NoteChatFeedback("g1", false)

	cur := st.Current()
	if cur.Social >= 0.8 {
		t.Fatalf("正常接话应降低社交欲，got %f", cur.Social)
	}
	if cur.Expression >= 0.8 {
		t.Fatalf("正常接话应降低表达欲，got %f", cur.Expression)
	}
	if cur.Boredom >= 0.6 {
		t.Fatalf("聊天应降低无聊，got %f", cur.Boredom)
	}
}

func TestNoteChatFeedbackAtMeIsStronger(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	_ = st.SaveDrives(0.5, 0.6, 0.5, 0.8, 0.8, now.Unix(), false, 0)
	w := &Watcher{store: st}
	w.NoteChatFeedback("g1", true)

	cur := st.Current()
	if cur.Social > 0.7 {
		t.Fatalf("被 @ 时应更明显地降低社交欲，got %f", cur.Social)
	}
	if cur.Expression > 0.72 {
		t.Fatalf("被 @ 时应更明显地降低表达欲，got %f", cur.Expression)
	}
}

func TestActiveActivityDrainsEnergy(t *testing.T) {
	st := newTestStore(t, true)
	_ = st.SetAutoWatch(false)
	now := time.Now()
	if err := st.SaveDrives(0.5, 0.2, 0.3, 0.3, 0.3, now.Add(-time.Hour).Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.BeginActivity("bilibili", "测试视频", 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.TickAt(now)

	if cur := st.Current(); cur.Energy >= 0.5 {
		t.Fatalf("做事应消耗精力，got %f", cur.Energy)
	}
}

func TestExhaustedForcesRest(t *testing.T) {
	st := newTestStore(t, true)
	_ = st.SetAutoWatch(false)
	now := time.Now()
	if err := st.SaveDrives(0, 0.9, 0.6, 0.9, 0.9, now.Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	f := &thinkLLM{reply: `{"thoughts":["还想再看一个"],"intent":"","action":{"type":"bilibili","mode":"random"}}`}
	w := &Watcher{store: st, thinker: NewThinker(f)}

	res, err := w.ThinkNow(context.Background(), ThinkTrigger{Manual: true, RelaxThrottle: true})
	if err != nil {
		t.Fatal(err)
	}
	if res == nil {
		t.Fatal("think should return a result")
	}
	if cur := st.Current(); cur.Energy < 0.25 {
		t.Fatalf("精力见底时应强制休息恢复精力，got %f", cur.Energy)
	}
}

func TestPresenceReliefCappedPerMinute(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	if err := st.SaveDrives(0.5, 0.6, 0.4, 0.9, 0.5, now.Add(-10*time.Second).Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	// 同一分钟刷 10 条消息，也最多只回落约 0.01。
	for i := 0; i < 10; i++ {
		w.notePresence()
	}
	w.TickAt(now)

	cur := st.Current()
	if cur.Social >= 0.9 {
		t.Fatalf("在场感应降低社交，got %f", cur.Social)
	}
	if cur.Social < 0.88 {
		t.Fatalf("一分钟最多回落约 0.01，got %f", cur.Social)
	}
	if cur.Boredom >= 0.6 {
		t.Fatalf("在场感应略降无聊，got %f", cur.Boredom)
	}
	if w.presenceSocial != 0 || w.presenceBoredom != 0 {
		t.Fatalf("结算后应清空待处理量: %f %f", w.presenceSocial, w.presenceBoredom)
	}
}

func TestPresenceSkippedWhileSleeping(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	_ = st.SaveDrives(0.5, 0.6, 0.4, 0.9, 0.5, now.Unix(), true, 0)
	w := &Watcher{store: st}
	w.notePresence()

	if w.presenceSocial != 0 || w.presenceBoredom != 0 {
		t.Fatalf("睡觉时不应累积在场感: %f %f", w.presenceSocial, w.presenceBoredom)
	}
}

func TestBumpCuriosity(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	_ = st.SaveDrives(0.5, 0.6, 0.4, 0.9, 0.5, now.Unix(), false, 0)
	w := &Watcher{store: st}
	w.bumpCuriosity(0.02)

	if cur := st.Current(); cur.Curiosity <= 0.4 {
		t.Fatalf("新链接应微抬好奇，got %f", cur.Curiosity)
	}
}

func TestDriveRatesStayBalanced(t *testing.T) {
	// 表达速率必须低于群里每小时能给的满足上限，否则会长期钉在 100%（19:05 实测过）。
	if driveExpressionRate >= maxExpressionSatisfactionPerHour {
		t.Fatalf("表达速率 %.2f 不低于满足上限 %.2f，会长期钉在满值", driveExpressionRate, maxExpressionSatisfactionPerHour)
	}
	// 看完/读完一次扣掉的量，不能超过 1.5 小时自然恢复，否则好奇/无聊会贴 0 很久。
	if 0.18 > driveCuriosityRate*1.5 {
		t.Fatalf("好奇扣减过大：一次 -0.18，1.5 小时只恢复 %.2f", driveCuriosityRate*1.5)
	}
	if 0.15 > driveBoredomRate*1.5 {
		t.Fatalf("无聊扣减过大：一次 -0.15，1.5 小时只恢复 %.2f", driveBoredomRate*1.5)
	}
	// 阈值 0.75 要能在 4 小时内自然爬到（否则永远不会自主醒过来）。
	if driveBoredomRate*4 < 0.75 || driveCuriosityRate*4 < 0.75 {
		t.Fatalf("无聊/好奇 4 小时爬不到阈值：%.2f / %.2f", driveBoredomRate*4, driveCuriosityRate*4)
	}
}

func TestMusicSatisfactionLowersBoredom(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	_ = st.SaveDrives(0.5, 0.9, 0.6, 0.3, 0.4, now.Unix(), false, 0)
	w := &Watcher{store: st}
	w.applyMusicSatisfaction()

	cur := st.Current()
	if cur.Boredom >= 0.9 {
		t.Fatalf("听歌应降低无聊，got %f", cur.Boredom)
	}
	if cur.Expression <= 0.4 {
		t.Fatalf("听歌应略抬表达欲，got %f", cur.Expression)
	}
}

func TestRestRestoresEnergy(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	_ = st.SaveDrives(0.0, 0.9, 0.6, 1.0, 0.7, now.Unix(), false, 0)
	w := &Watcher{store: st}
	w.applyRestSatisfaction()

	cur := st.Current()
	if cur.Energy < 0.25 {
		t.Fatalf("歇一会儿应恢复精力，got %f", cur.Energy)
	}
	if cur.Boredom >= 0.9 {
		t.Fatalf("休息也应略降无聊，got %f", cur.Boredom)
	}
}
