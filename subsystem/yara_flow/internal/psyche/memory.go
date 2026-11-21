package psyche

import (
	"context"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
)

// defaultMemory 心灵自身的经历写入目标；由 SetMemoryModule 注入，未装配时不写。
var defaultMemory *memory.Memory

// psycheScope 心灵日记/活动的作用域：机器人自己的生活，不归属任何群或用户。
var psycheScope = memory.Scope{Kind: "private", ID: "local_self"}

func setDefaultMemoryModule(m *memory.Memory) { defaultMemory = m }

// storeActivityEpisode 把一次完成的生活活动写进情景记忆。
// 以前只有日记会写 episode，没写日记的那天她在记忆里等于"没生活过"；
// 现在看片/读网页/搜索/翻文件各自留一条粒度更细的经历，思考时能按话题召回。
func storeActivityEpisode(activity, title, summary, feeling string, at time.Time, ref string) {
	if defaultMemory == nil {
		return
	}
	var parts []string
	if t := strings.TrimSpace(title); t != "" {
		parts = append(parts, "《"+cleanText(t, 40)+"》")
	}
	if s := strings.TrimSpace(summary); s != "" {
		parts = append(parts, cleanText(s, 200))
	}
	if f := strings.TrimSpace(feeling); f != "" {
		parts = append(parts, "当时的感受："+cleanText(f, 60))
	}
	text := strings.Join(parts, "；")
	if strings.TrimSpace(text) == "" {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	if _, err := saveEpisodeWithBusyRetry(defaultMemory, memory.EpisodeInput{
		Scope:         psycheScope,
		Topic:         activity,
		Summary:       text,
		Ref:           ref,
		Importance:    0.6,
		EventTS:       at,
		SubjectRole:   "bot",
		OwnerPersonID: "local_self",
	}); err != nil {
		logger.Sugar.Warnw("[心灵] 活动写入情景记忆失败", "error", err, "activity", activity, "ref", ref)
	}
}

// saveEpisodeWithBusyRetry 对 SQLite 的 "database is locked" 做两次短退避重试。
// 记忆入库和消息落库共用同一个 WAL 库，写入只会有一个赢家；
// 忙冲突是瞬时的，直接丢掉一条生活经历不值得。
func saveEpisodeWithBusyRetry(m *memory.Memory, in memory.EpisodeInput) (int64, error) {
	var (
		id  int64
		err error
	)
	for attempt := 0; attempt < 3; attempt++ {
		id, err = m.SaveEpisode(context.Background(), in)
		if err == nil || !isDatabaseBusyErr(err) {
			return id, err
		}
		time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
	}
	return id, err
}

func isDatabaseBusyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

func activityRef(id int64) string { return fmt.Sprintf("psyche:act:%d", id) }
