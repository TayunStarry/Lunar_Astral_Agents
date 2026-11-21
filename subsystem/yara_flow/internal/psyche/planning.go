package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

// planTask 在正式动手前做一次"只看不做"的规划：
// 心灵可能只说了"把这件事做成"，没说具体写哪些文件；办公先看房间和已有笔记，
// 自己定这是普通任务还是项目、交付哪些文件、分几步、怎么算做完。
// auto=true 时还要判断"从零新建项目 / 续做已有项目 / 不是项目"。
func (r *WorkRunner) planTask(ctx context.Context, box *Sandbox, brief TaskBrief, origin string, provider llm.ToolCallingProvider, budget int, projectHint string, auto bool) (TaskPlan, int, []string, error) {
	deliverRule := "- deliverables 写清楚路径：生活笔记放 " + dirLifeNotes + "/；多文件项目放 " + dirLifeProjects + "/<名字>/（目录以 / 结尾）；最多 16 个。\n- deliverables 每一项都必须是具体文件路径（带扩展名，或以 / 结尾的目录），不能写“10个文件”这类需求描述。\n- deliverables 至少 1 项，不能为空：这次只是核对/阅读，也要把结论写成一份笔记并列进来。"
	stepsRule := "- steps 写 3-12 步具体动作（例如“写 config.js”“跑一遍脚本”），不要写工具名；要交给委托人的成品写进 deliverables 即可，交付环节会自动把它发回群里，步骤里不用再写“发群”动作（写了也不算错）；done_when 写 1-5 条能核对的标准。"
	if origin == TaskOriginChat {
		deliverRule = "- 这次的工作区是 office/tasks 下的任务目录：普通任务的 deliverables 用任务内相对路径（例如 report.md、src/main.js），不要加 office/tasks 前缀；最多 16 个。\n- deliverables 每一项都必须是具体文件路径（带扩展名，或以 / 结尾的目录），不能写“10个文件”这类需求描述。\n- deliverables 至少 1 项，不能为空：这次只是核对/阅读，也要把结论写成一份笔记并列进来。"
	}
	scoped := strings.TrimSpace(brief.ProjectDir) != ""
	if scoped {
		deliverRule = "- 你现在站在项目目录里：deliverables 用项目内相对路径（例如 src/main.js）；必须包含 FEATURES.json 和 PROGRESS.md；最多 16 个；不要写 life/ 或 office/ 前缀，不要看别的项目。\n- deliverables 至少 1 项，不能为空：只是核对现状，也要更新 PROGRESS.md 并把它列进来。"
		stepsRule = "- steps 写 4-12 步具体动作（一个文件或一个功能算一步，例如“写 src/config.js”），不要写工具名；要交给委托人的成品写进 deliverables 即可，交付环节会自动把它发回群里；done_when 写 1-5 条能核对的标准。"
	}
	projectRule := ""
	if auto && !scoped {
		projectRoot := dirLifeProjects
		if origin == TaskOriginChat {
			projectRoot = dirOfficeProjects
		}
		projectRule = `
- 先判断这次是哪一种，填 project：
  * 只是写一个文件/一篇笔记/做一次分析：project 填空字符串。
  * 从零做一个多文件项目：project 填 "new"（会建在 ` + projectRoot + `/ 下）。
  * 接着做下面清单里的某个项目：project 填那个项目目录（完整相对路径，例如 ` + projectRoot + `/todo-20261028-120000）。
- 项目模式下 deliverables 用项目内相对路径（例如 src/config.js），不要写 life/、office/ 或项目目录前缀；最多 16 个。
- 如果需求点名了文件/功能数量（例如“至少10个文件”），计划里的实际文件数必须达到要求；不要用一份 README、结构说明或计划文档代替实际产物。`
		if strings.TrimSpace(projectHint) != "" {
			label := "可继续的项目（同群）："
			if origin != TaskOriginChat {
				label = "可继续的项目（她自己的）："
			}
			projectRule += "\n" + label + "\n" + projectHint
		}
	}
	system := `你在自己的房间里，先只看不做，为接下来的任务定一个可执行计划。

规则：
- 先用 list_files / outline_file / read_file / find_symbol 看房间和已有笔记，再决定要写哪些文件；不要写文件、不要下载、不要删除。
` + deliverRule + `
- inputs 只能填真实存在的文件，最多 8 个。
` + stepsRule + projectRule + `
- reference_url 只在需求里明确给了链接时填；没有就留空，不要自己找链接。
- 只输出 JSON：{"project":"","deliverables":["..."],"inputs":["..."],"steps":["..."],"done_when":["..."],"reference_url":""}，不要解释。

只输出 JSON，不要代码块。`
	user := "需求：\n" + brief.Objective
	if brief.Why != "" {
		user += "\n（为什么现在做：" + brief.Why + "）"
	}
	if len(brief.Inputs) > 0 {
		user += "\n已知可读：" + strings.Join(brief.Inputs, "、")
	}
	if brief.Deliverable != "" {
		user += "\n已知要交：" + brief.Deliverable
	}
	// 先给一份已有的文件地图：规划阶段就不用靠 list_files 一轮轮摸房间，
	// 也不会凭空编一个项目里不存在的文件。读不到索引时这段为空，不影响规划。
	if hint := r.planningMapHint(box); hint != "" {
		user += "\n\n房间里已有的文件（只是索引，按被引用程度排序；要改哪个先 read_file）：\n" + hint
	}

	messages := []llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}
	tools := r.planToolDefinitions()
	maxBudget := budget / 3
	if maxBudget <= 0 || maxBudget > 20000 {
		maxBudget = 20000
	}
	maxCalls := 6
	maxRounds := 3
	if scoped || auto {
		// 项目要多看几个文件才能定清单。
		maxCalls = 10
		maxRounds = 4
	}
	tokens := 0
	calls := 0
	var steps []string
	final := ""

	for round := 0; round < maxRounds; round++ {
		if tokens >= maxBudget || calls >= maxCalls {
			break
		}
		resp, err := provider.ChatWithTools(messages, tools)
		if err != nil {
			return TaskPlan{}, tokens, steps, err
		}
		if resp == nil {
			break
		}
		tokens += resp.PromptTokens + resp.CompletionTokens
		if len(resp.ToolCalls) == 0 {
			final = strings.TrimSpace(resp.Content)
			break
		}
		messages = append(messages, llm.NewAssistantToolCalls(resp.Content, resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			if calls >= maxCalls {
				break
			}
			calls++
			out := "计划阶段只能看，不能写、不能下载。"
			if planReadTool(tc.Function.Name) {
				out, _ = r.execTool(ctx, tc, box)
			}
			steps = append(steps, "计划·"+stepLine(tc.Function.Name, tc.Function.Arguments, out))
			messages = append(messages, llm.NewToolMessage(tc.ID, tc.Function.Name, out))
		}
	}
	if final == "" {
		messages = append(messages, llm.ChatMessage{
			Role:    "user",
			Content: "现在只输出计划 JSON：project / deliverables / inputs / steps / done_when / reference_url。",
		})
		if resp, err := r.llm.ChatEx(messages); err == nil && resp != nil {
			tokens += resp.PromptTokens + resp.CompletionTokens
			final = strings.TrimSpace(resp.Content)
		}
	}
	plan := ParseTaskPlan(final)
	stripProjectPrefixInPlan(&plan)
	normalizeErr := plan.Normalize(origin, box, brief.ReferenceURL != "", scoped)
	if normalizeErr != nil {
		// 计划本身不合格（例如交付物被写成一句需求）：带着错误重规划一次，别直接判死。
		logger.Sugar.Warnw("[心灵] 规划没定下来，再试一次", "goal", truncateRunes(brief.Objective, 60), "error", normalizeErr)
		fixed, rt := r.replanWithProblems(box, brief, origin, plan, []string{normalizeErr.Error()}, scoped, projectHint)
		tokens += rt
		if !fixed.IsZero() {
			if ferr := fixed.Normalize(origin, box, brief.ReferenceURL != "", scoped); ferr == nil {
				plan, normalizeErr = fixed, nil
			}
		}
	}
	if normalizeErr != nil {
		// 项目里的续做/核对段落，规划有时只给步骤不给文件；至少把 PROGRESS.md 当交付物，
		// 别让整段任务直接判成 plan_failed（自动推进愿望时会每半小时空转一次）。
		if len(plan.Deliverables) == 0 && (scoped || strings.TrimSpace(plan.Project) != "") {
			plan.Deliverables = []string{"PROGRESS.md"}
			if ferr := plan.Normalize(origin, box, brief.ReferenceURL != "", true); ferr == nil {
				logger.Sugar.Infow("[心灵] 计划没给交付物，按项目进度收下", "goal", truncateRunes(brief.Objective, 60))
				normalizeErr = nil
			}
		}
	}
	if normalizeErr != nil {
		return plan, tokens, steps, normalizeErr
	}
	// 计划自检：拿需求对一遍，缺文件/拿说明文档顶替/步骤写成工具名都会被指出来。
	// 不合格就用问题重规划一次；这是通用检查，不针对某几个关键词。
	ok, problems, ct := r.critiquePlan(brief, plan, projectHint)
	tokens += ct
	if !ok && len(problems) > 0 {
		if repaired, rt := r.replanWithProblems(box, brief, origin, plan, problems, scoped, projectHint); rt > 0 {
			tokens += rt
			plan = repaired
		}
	}
	if scoped || plan.Project != "" {
		// 项目会话必须留下功能清单和进度日志，缺了就补成交付物，收尾会核。
		plan.Deliverables = appendUniqueStrings(plan.Deliverables, "FEATURES.json", "PROGRESS.md")
	}
	return plan, tokens, steps, nil
}

// critiquePlan 让模型自己对照需求检查计划，通用地抓"数量不够、拿说明文档顶替、步骤是工具名"。
// 只说 ok 不解释；检查失败不阻断，交给下一步重规划。
func (r *WorkRunner) critiquePlan(brief TaskBrief, plan TaskPlan, projectHint string) (bool, []string, int) {
	if r.llm == nil {
		return true, nil, 0
	}
	raw, _ := json.Marshal(plan)
	hint := ""
	if strings.TrimSpace(projectHint) != "" {
		hint = "\n可继续的项目：\n" + projectHint + "\n如果需求是接着做已有项目，计划的 project 必须是清单里的某个目录；填 \"new\" 或空算不合格。"
	}
	req := []llm.ChatMessage{
		{Role: "system", Content: "你在检查一份计划能不能满足需求，不要替它辩护。只输出 JSON：{\"ok\":true|false,\"problems\":[\"...\"]}。"},
		{Role: "user", Content: fmt.Sprintf(`需求：
%s

计划：
%s

判断标准：
- 需求里若有明确数量（N 个文件 / N 个项目 / 每个项目一个文件），先数 deliverables 和 steps，少于要求的数量就 ok=false，problems 写“需求 X 个，计划只有 Y 个”。
- 需求要求的文件/功能必须落实成具体文件；用一份 README、结构说明或计划文档代替实际产物算不合格。
- deliverables 必须是具体文件路径（带扩展名，或以 / 结尾的目录），写成需求描述算不合格。
- 步骤必须是具体动作，不能是工具名；“交付/发回群里”这种步骤是允许的，交付环节会自动发文件。
- 计划要覆盖需求里明确点名的东西，不要漏。%s
如果 ok=false，problems 写清楚缺什么。`, brief.Objective, string(raw), hint)},
	}
	resp, err := r.llm.ChatEx(req)
	if err != nil || resp == nil {
		return true, nil, 0
	}
	tokens := resp.PromptTokens + resp.CompletionTokens
	var out struct {
		OK       bool     `json:"ok"`
		Problems []string `json:"problems"`
	}
	if json.Unmarshal([]byte(extractJSONObject(resp.Content)), &out) != nil {
		return true, nil, tokens
	}
	var problems []string
	for _, p := range out.Problems {
		if p = strings.TrimSpace(p); p != "" {
			problems = append(problems, truncateRunes(p, 120))
		}
		if len(problems) >= 5 {
			break
		}
	}
	return out.OK, problems, tokens
}

// replanWithProblems 带着自检发现的问题重规划一次；失败就保留原计划。
func (r *WorkRunner) replanWithProblems(box *Sandbox, brief TaskBrief, origin string, current TaskPlan, problems []string, scoped bool, projectHint string) (TaskPlan, int) {
	if r.llm == nil {
		return current, 0
	}
	raw, _ := json.Marshal(current)
	hint := ""
	if strings.TrimSpace(projectHint) != "" {
		hint = "\n可继续的项目：\n" + projectHint
	}
	req := []llm.ChatMessage{
		{Role: "system", Content: "你只输出计划 JSON，不要解释、不要代码块。"},
		{Role: "user", Content: fmt.Sprintf(`需求：
%s

上一版计划：
%s

上一版没满足的地方：
- %s
%s

请修正后重新输出完整计划 JSON：{"project":"","deliverables":["..."],"inputs":["..."],"steps":["..."],"done_when":["..."],"reference_url":""}`, brief.Objective, string(raw), strings.Join(problems, "\n- "), hint)},
	}
	resp, err := r.llm.ChatEx(req)
	if err != nil || resp == nil {
		return current, 0
	}
	tokens := resp.PromptTokens + resp.CompletionTokens
	p := ParseTaskPlan(resp.Content)
	stripProjectPrefixInPlan(&p)
	if err := p.Normalize(origin, box, brief.ReferenceURL != "", scoped); err != nil || p.IsZero() {
		return current, tokens
	}
	return p, tokens
}

// extractJSONObject 从模型回复里取出第一段 JSON 对象，兼容代码块和前后废话。
func extractJSONObject(s string) string {
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return s
	}
	return s[start : end+1]
}

func (r *WorkRunner) planToolDefinitions() []llm.ToolDefinition {
	allowed := map[string]bool{
		"list_files": true, "glob": true, "list_archive": true, "read_file": true,
		"search_text": true, "recent_messages": true,
		"outline_file": true, "read_image": true, "find_symbol": true, "find_references": true,
	}
	all := r.toolDefinitions()
	out := make([]llm.ToolDefinition, 0, len(all))
	for _, d := range all {
		if allowed[d.Function.Name] {
			out = append(out, d)
		}
	}
	return out
}

func planReadTool(name string) bool {
	switch name {
	case "list_files", "glob", "list_archive", "read_file", "search_text",
		"recent_messages", "outline_file", "read_image", "find_symbol", "find_references":
		return true
	}
	return false
}
