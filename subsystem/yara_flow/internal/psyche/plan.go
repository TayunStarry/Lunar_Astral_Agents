package psyche

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"YaraFlow/internal/harness"
)

// PlanItem 计划里的一步，带状态；收尾按"还欠不欠工作"判。
type PlanItem struct {
	Text   string `json:"text"`
	Status string `json:"status"` // pending | doing | done | blocked
	Note   string `json:"note,omitempty"`
}

// TaskPlan 是"办公自己定下来的计划"：交付哪些文件、只读哪些、分几步、怎么算做完。
// 心灵只需要说"要什么"，不必列出每一个文件；执行前先看房间，再把计划定下来。
type TaskPlan struct {
	Project      string     `json:"project,omitempty"` // ""=普通任务；"new"=新建项目；"projects/..."=续做已有项目
	Deliverables []string   `json:"deliverables"`
	Inputs       []string   `json:"inputs,omitempty"`
	Steps        []string   `json:"steps,omitempty"`
	Items        []PlanItem `json:"items,omitempty"`
	DoneWhen     []string   `json:"done_when,omitempty"`
	ReferenceURL string     `json:"reference_url,omitempty"`
}

// IsZero 判断计划是不是空的。
func (p TaskPlan) IsZero() bool {
	return len(p.Deliverables) == 0 && len(p.Inputs) == 0 && len(p.Steps) == 0 && len(p.Items) == 0 && p.Project == ""
}

func (p TaskPlan) Encode() string {
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ParseTaskPlan 从任务行/模型输出里解析计划；坏 JSON 返回空计划。
func ParseTaskPlan(raw string) TaskPlan {
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return TaskPlan{}
	}
	var p TaskPlan
	if err := json.Unmarshal([]byte(raw[start:end+1]), &p); err != nil {
		return TaskPlan{}
	}
	return p
}

// stripProjectPrefixInPlan 处理"计划已经声明项目、交付物却写成完整项目路径"的情况。
// 规划器会把看到的 life/projects/xxx/src/a.js 原样填进 deliverables；
// 一旦计划里有 project，交付物就必须是项目内相对路径。先换算再校验，
// 避免整份计划因为一个前缀作废、退回满屋乱跑（#152/#153/#154）。
func stripProjectPrefixInPlan(p *TaskPlan) {
	if p == nil {
		return
	}
	proj := strings.TrimRight(strings.TrimSpace(p.Project), "/")
	if proj == "" || proj == "new" {
		return
	}
	p.Deliverables = projectRelativePaths(p.Deliverables, proj)
}

// Normalize 清洗计划并校验落点；不合格就返回错误，不带着糊涂计划开工。
func (p *TaskPlan) Normalize(origin string, box *Sandbox, allowRef bool, projectScoped ...bool) error {
	scoped := len(projectScoped) > 0 && projectScoped[0]
	// project：""=普通任务；"new"=新建；life/office 下的项目目录=续做已有项目。
	if raw := strings.TrimSpace(p.Project); raw != "" {
		if raw == "new" || raw == "新建" || raw == "新项目" || raw == "true" {
			p.Project = "new"
		} else {
			raw = normalizeRelPath(raw)
			ok := strings.HasPrefix(raw, dirLifeProjects+"/") || strings.HasPrefix(raw, dirOfficeProjects+"/")
			if raw == "" || strings.Contains(raw, "..") || !ok {
				p.Project = ""
			} else {
				p.Project = strings.TrimSuffix(raw, "/")
			}
		}
	}
	if p.Project != "" {
		// 项目内的交付物是项目相对路径。
		scoped = true
	}
	// 一次任务最多 16 个交付物、12 步：需求点名 10 个文件时不能再被截断。
	deliverLimit := 16
	stepLimit := 12
	seen := map[string]bool{}
	var outs []string
	for _, d := range p.Deliverables {
		d = normalizeDeliverablePath(d)
		if d == "" || seen[d] || isScratchPath(d) {
			continue
		}
		// 需求描述（例如"10个实际项目文件"）不是交付路径：丢掉，别拿它去验收。
		if !isPlausibleDeliverable(d) {
			continue
		}
		if scoped {
			// 项目会话的路径是"项目内相对路径"；只要不出目录、不写下载/临时素材即可。
			if strings.Contains(d, "..") || strings.HasPrefix(d, "/") ||
				strings.HasPrefix(d, "life/") || strings.HasPrefix(d, "office/") {
				return fmt.Errorf("项目内交付路径不合法：%s", d)
			}
		} else if err := validateDeliverable(d, origin, 0); err != nil {
			return err
		}
		seen[d] = true
		outs = append(outs, d)
		if len(outs) >= deliverLimit {
			break
		}
	}
	if len(outs) == 0 {
		return fmt.Errorf("计划里没有交付物")
	}
	p.Deliverables = outs

	if box != nil {
		seenIn := map[string]bool{}
		var ins []string
		for _, in := range p.Inputs {
			in = normalizeRelPath(in)
			if in == "" || seenIn[in] {
				continue
			}
			abs, err := box.Resolve(in)
			if err != nil {
				continue
			}
			if info, serr := os.Stat(abs); serr != nil || info.IsDir() {
				continue
			}
			seenIn[in] = true
			ins = append(ins, in)
			if len(ins) >= 8 {
				break
			}
		}
		p.Inputs = ins
	}

	var steps []string
	for _, s := range p.Steps {
		if c := cleanText(s, 80); c != "" && !isToolNameStep(c) {
			steps = append(steps, c)
		}
		if len(steps) >= stepLimit {
			break
		}
	}
	p.Steps = steps
	if len(p.Items) == 0 {
		for _, s := range steps {
			p.Items = append(p.Items, PlanItem{Text: s, Status: "pending"})
		}
	} else {
		var items []PlanItem
		for _, it := range p.Items {
			text := cleanText(it.Text, 80)
			if text == "" || isToolNameStep(text) {
				continue
			}
			status := normalizePlanStatus(it.Status)
			items = append(items, PlanItem{Text: text, Status: status, Note: cleanText(it.Note, 80)})
			if len(items) >= stepLimit {
				break
			}
		}
		p.Items = items
		if len(p.Steps) == 0 {
			for _, it := range items {
				p.Steps = append(p.Steps, it.Text)
			}
		}
	}

	var done []string
	for _, s := range p.DoneWhen {
		if c := cleanText(s, 80); c != "" {
			done = append(done, c)
		}
		if len(done) >= 5 {
			break
		}
	}
	p.DoneWhen = done

	if !allowRef || !isPublicHTTPURL(p.ReferenceURL) {
		p.ReferenceURL = ""
	}
	return nil
}

// planToolNames 计划步骤里常见的一种坏输出：模型把工具名当成了步骤。
// 这种步骤既不是动作也没法完成，直接丢掉，避免计划永远停在 pending。
var planToolNames = map[string]bool{
	"list_files": true, "list_archive": true, "read_file": true, "search_text": true, "glob": true,
	"recent_messages": true, "outline_file": true, "read_image": true, "find_symbol": true, "find_references": true,
	"write_file": true, "edit_file": true, "apply_patch": true, "delete_file": true, "archive_files": true,
	"run_command": true, "terminal_open": true, "terminal_read": true, "terminal_list": true, "terminal_close": true, "run_project_check": true, "git_checkpoint": true,
	"todo_write": true, "submit_result": true, "present": true,
	"download_file": true, "browse": true, "send_group_message": true, "task_history": true,
}

func isToolNameStep(s string) bool {
	return planToolNames[strings.ToLower(strings.TrimSpace(s))]
}

func normalizePlanStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "doing", "in_progress", "started":
		return "doing"
	case "done", "completed", "完成", "做完":
		return "done"
	case "blocked", "block", "卡住":
		return "blocked"
	default:
		return "pending"
	}
}

// ApplyTodos 用整张清单替换现有待办（不是增量追加）。
// 解析与三态校验交给 harness；这里只把状态映射成办公内部状态。
func (p *TaskPlan) ApplyTodos(raw string) (string, bool) {
	todos, err := harness.ParseTodos(raw)
	if err != nil {
		return err.Error(), false
	}
	items := make([]PlanItem, 0, len(todos))
	for _, t := range todos {
		// 工具名不是步骤：静默丢掉这一条，不让整张清单因为一行写错被退回。
		if isToolNameStep(t.Content) {
			continue
		}
		status := "pending"
		switch t.Status {
		case harness.TodoInProgress:
			status = "doing"
		case harness.TodoCompleted:
			status = "done"
		case harness.TodoBlocked:
			status = "blocked"
		}
		items = append(items, PlanItem{Text: t.Content, Status: status})
	}
	if len(items) == 0 {
		return "待办要写“做什么”，不要只写工具名。", false
	}
	p.Items = items
	// Steps 是旧的计划字段，交接文档/提示词还在用它；保持一致。
	p.Steps = make([]string, 0, len(items))
	for _, it := range items {
		p.Steps = append(p.Steps, it.Text)
	}
	return todos.Message(), true
}

// ReconcileArtifacts 把"步骤里点名的文件已经写出来"的项标成 done。
// 分段续跑时计划项状态不会自动更新：DELIVERABLES.md 明明写了，最后仍被判 partial，
// 下一个任务又被派去重写一遍（#25→#26 就是这么白跑了一趟）。
func (p *TaskPlan) ReconcileArtifacts(artifacts []string) int {
	if p == nil || len(artifacts) == 0 {
		return 0
	}
	have := map[string]bool{}
	for _, a := range artifacts {
		rel := normalizeRelPath(a)
		have[rel] = true
		have[filepath.Base(rel)] = true
	}
	fixed := 0
	for i := range p.Items {
		if p.Items[i].Status == "done" || p.Items[i].Status == "blocked" {
			continue
		}
		for _, name := range fileNamesInText(p.Items[i].Text) {
			if have[name] || have[filepath.Base(name)] {
				p.Items[i].Status = "done"
				if p.Items[i].Note == "" {
					p.Items[i].Note = "已产出"
				}
				fixed++
				break
			}
		}
	}
	return fixed
}

var fileNameRe = regexp.MustCompile(`[\p{L}\p{N}_./-]+\.(md|py|js|ts|go|json|txt|csv|ya?ml|html|toml)`)

// fileNamesInText 从计划步骤的文字里抽出文件路径（只认带扩展名的，避免误判普通词）。
func fileNamesInText(text string) []string {
	var out []string
	for _, m := range fileNameRe.FindAllString(text, -1) {
		if rel := normalizeRelPath(m); rel != "" {
			out = append(out, rel)
		}
	}
	return out
}

// MarkOpenDone 把还没完成的计划项标成 done。
// 用于"交付物已经全部落盘"的收尾：模型常常忘了回头勾待办，不能因此把做完的活判成一半。
func (p *TaskPlan) MarkOpenDone(note string) int {
	if p == nil {
		return 0
	}
	n := 0
	for i := range p.Items {
		if p.Items[i].Status == "done" || p.Items[i].Status == "blocked" {
			continue
		}
		p.Items[i].Status = "done"
		if p.Items[i].Note == "" {
			p.Items[i].Note = note
		}
		n++
	}
	return n
}

// OpenItems 返回还没完成（pending/doing）的步骤。
func (p TaskPlan) OpenItems() []string {
	var out []string
	for _, it := range p.Items {
		if it.Status != "done" {
			out = append(out, it.Text)
		}
	}
	return out
}

// ApplyPlan 把计划合并进工单：交付物、只读输入、完成标准都换成计划里的。
func (b *TaskBrief) ApplyPlan(p TaskPlan) {
	if len(p.Deliverables) == 0 {
		return
	}
	b.Outputs = p.Deliverables
	b.Deliverable = p.Deliverables[0]
	if len(p.Inputs) > 0 {
		// 群聊续接带进来的文件不能被规划结果顶掉，合并去重。
		b.Inputs = appendUniqueStrings(b.Inputs, p.Inputs...)
	}
	if len(p.DoneWhen) > 0 {
		b.DoneWhen = p.DoneWhen
	}
	if p.ReferenceURL != "" {
		b.ReferenceURL = p.ReferenceURL
	}
	if b.Mode == TaskModeRead || b.Mode == "" {
		b.Mode = TaskModeWrite
	}
}

// outputsOfBrief 返回这次任务允许写/必须交的所有路径（目录以 / 结尾）。
func outputsOfBrief(b TaskBrief) []string {
	if len(b.Outputs) > 0 {
		return b.Outputs
	}
	if b.Deliverable != "" {
		return []string{b.Deliverable}
	}
	return nil
}
