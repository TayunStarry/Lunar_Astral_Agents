package psyche

import (
	"fmt"
	"strings"
)

// sameGoalText 把两段目标归一后比较：忽略空白、标点和大小写。
// 聊天侧重复调用同一个工具时，目标通常是同一句话的逐字复制。
func sameGoalText(a, b string) bool {
	norm := func(s string) string {
		var b strings.Builder
		for _, r := range strings.ToLower(s) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	na, nb := norm(a), norm(b)
	return na != "" && na == nb
}

// admitChatTask 群聊委托的准入：同一群里已经在做的同一件活，不再重复入队。
// 聊天侧偶尔会把一次请求拆成两次工具调用；重复任务会各自跑一遍、各发一遍群。
func (w *Watcher) admitChatTask(spec TaskSpec, brief TaskBrief) error {
	group := strings.TrimSpace(spec.SourceGroup)
	if group == "" {
		return nil
	}
	for _, status := range []string{TaskQueued, TaskRunning} {
		list, err := w.store.Tasks(status, 50)
		if err != nil {
			continue
		}
		for i := range list {
			t := &list[i]
			if strings.TrimSpace(t.SourceGroup) != group {
				continue
			}
			if sameGoalText(t.Goal, brief.Objective) || goalSimilarity(t.Goal, brief.Objective) >= 0.6 {
				return fmt.Errorf("这个群里同一件活已经在做了，等它做完再说")
			}
		}
	}
	return nil
}
