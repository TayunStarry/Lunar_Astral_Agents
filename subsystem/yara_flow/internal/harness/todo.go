package harness

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// TodoStatus 是待办的三态，外加办公需要的 blocked。
type TodoStatus string

const (
	TodoPending    TodoStatus = "pending"
	TodoInProgress TodoStatus = "in_progress"
	TodoCompleted  TodoStatus = "completed"
	TodoBlocked    TodoStatus = "blocked"

	MaxTodoItems = 12
)

// TodoItem 一条待办；内容是短祈使句，不写工具名。
type TodoItem struct {
	Content string     `json:"content"`
	Status  TodoStatus `json:"status"`
}

// UnmarshalJSON 兼容常见的字段名偏差：content/title/text/step/task/description
// 都当作同一条待办的文字。模型写错字段名不该让整张清单被拒；
// 全都对不上时，退一步取对象里第一个非空字符串字段（status 除外）。
func (it *TodoItem) UnmarshalJSON(data []byte) error {
	var raw struct {
		Content     string `json:"content"`
		Title       string `json:"title"`
		Text        string `json:"text"`
		Step        string `json:"step"`
		Task        string `json:"task"`
		Description string `json:"description"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	content := raw.Content
	for _, alt := range []string{raw.Title, raw.Text, raw.Step, raw.Task, raw.Description} {
		if strings.TrimSpace(content) != "" {
			break
		}
		content = alt
	}
	if strings.TrimSpace(content) == "" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) == nil {
			keys := make([]string, 0, len(fields))
			for k := range fields {
				if k != "status" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				var s string
				if json.Unmarshal(fields[k], &s) == nil && strings.TrimSpace(s) != "" {
					content = s
					break
				}
			}
		}
	}
	it.Content = content
	it.Status = TodoStatus(raw.Status)
	return nil
}

// TodoList 是一次整表替换后的完整清单。
type TodoList []TodoItem

// TodoCounts 返回各状态数量，供模型确认它写对了。
type TodoCounts struct {
	Pending    int `json:"pending"`
	InProgress int `json:"in_progress"`
	Completed  int `json:"completed"`
	Blocked    int `json:"blocked"`
	Total      int `json:"total"`
}

// Counts 统计各状态。
func (l TodoList) Counts() TodoCounts {
	var c TodoCounts
	for _, it := range l {
		switch it.Status {
		case TodoInProgress:
			c.InProgress++
		case TodoCompleted:
			c.Completed++
		case TodoBlocked:
			c.Blocked++
		default:
			c.Pending++
		}
	}
	c.Total = len(l)
	return c
}

// Open 返回还没完成的步骤（blocked 也算欠着）。
func (l TodoList) Open() []string {
	var out []string
	for _, it := range l {
		if it.Status != TodoCompleted {
			out = append(out, it.Content)
		}
	}
	return out
}

// Message 是回给模型的一段可核对文本。
func (l TodoList) Message() string {
	c := l.Counts()
	msg := fmt.Sprintf("已更新待办：%d 条（%d 未开始，%d 进行中，%d 已完成", c.Total, c.Pending, c.InProgress, c.Completed)
	if c.Blocked > 0 {
		msg += fmt.Sprintf("，%d 卡住", c.Blocked)
	}
	msg += "）。"
	if open := l.Open(); len(open) > 0 {
		msg += "还没完成：" + strings.Join(open, "、")
	} else {
		msg += "全部完成。"
	}
	return msg
}

// ParseTodos 解析 todo_write 参数：整表替换、内容非空且不重复、最多 12 条、
// 同一时间最多一个 in_progress。非法输入返回给模型重试，不改旧清单。
func ParseTodos(raw string) (TodoList, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("没给 todos 清单；把要做的步骤一次写全（整表替换）")
	}
	var payload struct {
		Todos []TodoItem `json:"todos"`
		Items []TodoItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		// 模型偶尔直接给数组而不是 {"todos":[...]}，兼容一下。
		var direct []TodoItem
		if derr := json.Unmarshal([]byte(raw), &direct); derr != nil {
			return nil, fmt.Errorf("参数不是合法 JSON：%v", err)
		}
		payload.Todos = direct
	}
	payload.Todos = append(payload.Todos, payload.Items...)
	if len(payload.Todos) == 0 {
		return nil, fmt.Errorf("todos 是空的；已完成的和还没做的都要列出来")
	}
	out := make(TodoList, 0, len(payload.Todos))
	seen := map[string]bool{}
	inProgress := 0
	for _, it := range payload.Todos {
		content := clipRunes(strings.TrimSpace(it.Content), 80)
		// 空步骤直接跳过，不因为一条写空就退掉整张清单。
		if content == "" || seen[content] {
			continue
		}
		seen[content] = true
		status, err := normalizeTodoStatus(string(it.Status))
		if err != nil {
			return nil, err
		}
		if status == TodoInProgress {
			inProgress++
		}
		out = append(out, TodoItem{Content: content, Status: status})
		if len(out) >= MaxTodoItems {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("todos 里没有有效的步骤；每条至少要有一句要做什么")
	}
	if inProgress > 1 {
		return nil, fmt.Errorf("同一时间最多一个 in_progress，现在有 %d 个；只留一个正在做的，别的改成 pending", inProgress)
	}
	return out, nil
}

func normalizeTodoStatus(s string) (TodoStatus, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "pending", "todo", "待办", "未开始":
		return TodoPending, nil
	case "in_progress", "doing", "进行中", "正在做":
		return TodoInProgress, nil
	case "completed", "complete", "done", "完成", "做完":
		return TodoCompleted, nil
	case "blocked", "block", "卡住", "阻塞":
		return TodoBlocked, nil
	default:
		return "", fmt.Errorf("status 必须是 pending / in_progress / completed / blocked，收到 %q", s)
	}
}

func clipRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max <= 0 || len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
