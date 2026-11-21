package psyche

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// 任务模式：写东西、读东西、需要上网拿资料。
// write 必须有交付物；read 只要读明白；research 允许用工单里的参考链接去获取素材。
const (
	TaskModeAuto     = "auto" // 由规划阶段看需求后自己决定：普通文件任务 / 项目会话 / 续做已有项目
	TaskModeWrite    = "write"
	TaskModeRead     = "read"
	TaskModeResearch = "research"
	TaskModeProject  = "project"
)

// 失败原因分类。落库后前台能一眼看出卡在哪，心灵下次也知道该换什么办法。
const (
	FailNoAction      = "no_action"      // 一个工具都没调
	FailNoDeliverable = "no_deliverable" // 该写文件却什么都没写出来
	FailVerifyFailed  = "verify_failed"  // 写了，但验收不过（空文件/路径不对/解析失败）
	FailOffBrief      = "off_brief"      // 想做工单外的事，被前置拦截
	FailBudget        = "budget"         // 预算用完
	FailToolError     = "tool_error"     // 工具连续失败
	FailNoResult      = "no_result"      // 做了几步但没有可读结论
	FailBadBrief      = "bad_brief"      // 工单本身不合格
	FailPlanFailed    = "plan_failed"    // 该先规划，却没定下交付物
	FailBlocked       = "blocked"        // 需要人决定
)

// defaultDoneWhen 派活的人往往看不到项目，写不出靠谱的验收标准；按模式给一条能核对的默认值。
// 规划阶段产出的 done_when 会覆盖它。
func defaultDoneWhen(mode string) []string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case TaskModeWrite, TaskModeProject:
		return []string{"目标文件（或项目目录）存在且非空，能读回并说清这次改了什么"}
	case TaskModeRead:
		return []string{"产出一份说得清的结论，并指出依据的文件与行"}
	default:
		return []string{"留下一份能读回来的结果，写清做到了什么、依据是什么"}
	}
}

// TaskBrief 一次办公任务的完整契约：心灵写，执行器只读，验收器按它核对。
// 这是心灵与办公之间唯一的交接物——不再靠"goal + 一条链接"猜。
type TaskBrief struct {
	Objective     string   `json:"objective"`                // 要做什么，完整一段，不截断
	Why           string   `json:"why,omitempty"`            // 为什么现在做，执行器据此判断取舍
	ProjectDir    string   `json:"project_dir,omitempty"`    // 项目目录（agent_home 相对）；空=由办公新建
	Workspace     string   `json:"workspace,omitempty"`      // 本地聊天选定的办公区绝对路径；空=默认办公目录
	Deliverable   string   `json:"deliverable,omitempty"`    // 主交付物；不知道时留空，由办公先规划
	Outputs       []string `json:"outputs,omitempty"`        // 多个交付物（规划阶段补齐；目录以 / 结尾）
	Inputs        []string `json:"inputs,omitempty"`         // 只读的已有文件，必须真实存在
	ReferenceURL  string   `json:"reference_url,omitempty"`  // 只有明确要下载/看时才填
	ReferenceName string   `json:"reference_name,omitempty"` // 这个链接对应的文件名（群文件只有直链时用）
	Prefetched    bool     `json:"prefetched,omitempty"`     // 开工前已经把参考链接下载到本地
	NonGoals      []string `json:"non_goals,omitempty"`      // 明确不做的事
	DoneWhen      []string `json:"done_when,omitempty"`      // 1-3 条可核对的标准
	WishID        int64    `json:"wish_id,omitempty"`        // 挂到哪个愿望
	Mode          string   `json:"mode,omitempty"`           // write | read | research
}

// IsZero 判断这份工单是不是空的（旧任务只有 goal）。
func (b TaskBrief) IsZero() bool {
	return strings.TrimSpace(b.Objective) == "" && strings.TrimSpace(b.Deliverable) == "" &&
		len(b.Inputs) == 0 && strings.TrimSpace(b.ReferenceURL) == "" && strings.TrimSpace(b.ProjectDir) == ""
}

// Encode 把工单压成入库用的 JSON。
func (b TaskBrief) Encode() string {
	raw, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ParseTaskBrief 从任务行里解析工单；空串返回空工单。
func ParseTaskBrief(raw string) TaskBrief {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TaskBrief{}
	}
	var b TaskBrief
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return TaskBrief{}
	}
	return b
}

// Normalize 把模型给的工单收成可执行的样子，并校验边界。
// 不合格直接返回错误：宁可不建任务，也不要让它带着一份坏掉的工单跑 14 步。
func (b *TaskBrief) Normalize(origin string, taskID int64, box *Sandbox) error {
	b.Objective = cleanText(b.Objective, 300)
	b.Why = cleanText(b.Why, 120)
	if b.Objective == "" {
		return fmt.Errorf("工单没有目标")
	}
	if b.Mode == "" {
		// 已经明确给了交付物就按写任务跑；其余交给规划阶段看需求后自己判断。
		if strings.TrimSpace(b.Deliverable) != "" || len(b.Outputs) > 0 {
			b.Mode = TaskModeWrite
		} else {
			b.Mode = TaskModeAuto
		}
	}
	switch b.Mode {
	case TaskModeAuto, TaskModeWrite, TaskModeRead, TaskModeResearch, TaskModeProject:
	default:
		b.Mode = TaskModeRead
	}

	if b.ProjectDir != "" {
		b.ProjectDir = strings.TrimSuffix(normalizeRelPath(b.ProjectDir), "/")
		if b.ProjectDir == "" || strings.Contains(b.ProjectDir, "..") {
			return fmt.Errorf("项目目录不合法")
		}
		if origin == TaskOriginPsyche && !strings.HasPrefix(b.ProjectDir, dirLifeProjects+"/") {
			return fmt.Errorf("她自己的项目要放在 %s 下，收到的是 %s", dirLifeProjects, b.ProjectDir)
		}
	}

	// 多交付物：清洗、去重、逐个校验落点。
	if len(b.Outputs) > 0 {
		seen := map[string]bool{}
		var kept []string
		for _, p := range b.Outputs {
			p = normalizeDeliverablePath(p)
			if p == "" || seen[p] {
				continue
			}
			if err := validateDeliverable(p, origin, taskID); err != nil {
				return err
			}
			seen[p] = true
			kept = append(kept, p)
			if len(kept) >= 8 {
				break
			}
		}
		b.Outputs = kept
	}
	if b.Deliverable != "" {
		b.Deliverable = normalizeDeliverablePath(b.Deliverable)
		if err := validateDeliverable(b.Deliverable, origin, taskID); err != nil {
			return err
		}
	}
	if b.Deliverable == "" && len(b.Outputs) > 0 {
		b.Deliverable = b.Outputs[0]
	}
	if b.Deliverable != "" && len(b.Outputs) == 0 {
		b.Outputs = []string{b.Deliverable}
	}
	// 她自己想写东西但没写清交付到哪：允许——执行前会先做只读规划，
	// 由办公自己看房间、定交付物。只有规划也定不下来时才失败。

	if len(b.Inputs) > 0 {
		seen := map[string]bool{}
		var kept []string
		for _, p := range b.Inputs {
			p = normalizeRelPath(p)
			if p == "" || seen[p] {
				continue
			}
			if box != nil {
				abs, err := box.Resolve(p)
				if err != nil {
					continue
				}
				if info, err := os.Stat(abs); err != nil || info.IsDir() {
					continue
				}
			}
			seen[p] = true
			kept = append(kept, p)
			if len(kept) >= 5 {
				break
			}
		}
		b.Inputs = kept
	}

	// done_when 里明确说要"写进/更新"的已有输入文件，也要进 outputs 一起验收。
	// 否则判据写着"结果记到 docs/x.json"，验收只核对主交付物，报告没改也算 done（任务 #69）。
	promoteDoneWhenInputs(b, origin, taskID)

	b.ReferenceURL = strings.TrimSpace(b.ReferenceURL)
	if b.ReferenceURL != "" && !isPublicHTTPURL(b.ReferenceURL) {
		b.ReferenceURL = ""
	}

	var done []string
	for _, s := range b.DoneWhen {
		if c := cleanText(s, 80); c != "" {
			done = append(done, c)
		}
		if len(done) >= 3 {
			break
		}
	}
	if len(done) == 0 && b.Deliverable != "" {
		done = []string{"交付物存在且不是空文件"}
	}
	b.DoneWhen = done

	// 默认边界：工单没提的东西一律不碰。执行器看到的是这几条，不是泛泛的"别乱来"。
	defaults := []string{
		"工单没提的链接不下载",
		"不改交付物以外的文件",
		"不执行下载下来的任何文件",
	}
	for _, d := range defaults {
		if !containsString(b.NonGoals, d) {
			b.NonGoals = append(b.NonGoals, d)
		}
	}
	return nil
}

// NeedsPlan 判断是否需要执行前先做一次只读规划。
// 她自己只说了"要做什么"、没说交付到哪时，由办公看房间后自己定文件。
func (b TaskBrief) NeedsPlan() bool {
	// auto 一定要先规划：普通任务还是项目、要不要续做，都从这一步定。
	if b.Mode == TaskModeAuto {
		return true
	}
	if b.Mode == TaskModeRead || b.Mode == TaskModeResearch {
		return false
	}
	if b.Mode == TaskModeProject {
		// 项目首段要规划；续跑时交付清单已经写回工单，不再重规划。
		return len(b.Outputs) == 0
	}
	return b.Deliverable == "" || len(b.Outputs) == 0
}

// Render 渲染成执行器一眼能读懂、且能照着做的工单块。
func (b TaskBrief) Render() string {
	var sb strings.Builder
	sb.WriteString("本次工单（以此为准，不要自行发挥）：\n")
	sb.WriteString("目标：" + b.Objective + "\n")
	if b.Why != "" {
		sb.WriteString("为什么做：" + b.Why + "\n")
	}
	if b.ProjectDir != "" {
		sb.WriteString("项目目录：" + b.ProjectDir + "（所有文件都在这个目录里，不要读写别的项目）\n")
	}
	if len(b.Outputs) > 0 {
		sb.WriteString("交付：" + strings.Join(b.Outputs, "、") + "（必须写到这些路径；目录以 / 结尾；已有文件用 edit_file 合并，不要新建第二个版本）\n")
	} else if b.Deliverable != "" {
		sb.WriteString("交付：" + b.Deliverable + "（必须写到这个路径；已有就用 edit_file 合并，不要新建第二个版本）\n")
	}
	if len(b.Inputs) > 0 {
		sb.WriteString("只读这些：" + strings.Join(b.Inputs, "、") + "\n")
		sb.WriteString("- 先 read_file 读其中一个再决定下一步；一个都没读之前不要 submit_result(blocked)。\n")
	}
	if b.Prefetched {
		sb.WriteString("工单带的参考文件已经下载好了（见上面的只读列表），直接 read_file，不要再下载一次。\n")
	}
	if b.ReferenceURL != "" {
		// URL 必须单独一行：直接跟中文说明时，小模型会把"（对应文件：xxx）"一起塞进 url 参数。
		sb.WriteString("参考链接：\n" + b.ReferenceURL + "\n")
		if b.ReferenceName != "" {
			sb.WriteString("对应文件：" + b.ReferenceName + "\n")
		}
		sb.WriteString("- 如果目标文件不在房间里，第一步就用 download_file 下载上面这条链接，下载完再读；链接有时效，不要拖。\n")
		sb.WriteString("- download_file 的 url 参数只填链接本身（那一整行，以 http 开头），不要带文件名、括号或说明。\n")
		sb.WriteString("- 不要因为 glob 没找到就直接 submit_result(blocked)：只有下载真的报错（过期/403/404）才算缺资料。\n")
	}
	if len(b.NonGoals) > 0 {
		sb.WriteString("不要做：" + strings.Join(b.NonGoals, "；") + "\n")
	}
	if len(b.DoneWhen) > 0 {
		var items []string
		for i, d := range b.DoneWhen {
			items = append(items, fmt.Sprintf("%d) %s", i+1, d))
		}
		sb.WriteString("完成标准：" + strings.Join(items, " "))
		sb.WriteString("\n完成标准优先：如果上面的目标/清单不足以让它成立，先定位真实断点，再做交付物范围内的最小必要修正，并在 submit_result 的 summary 里说明偏离清单的原因；不能伪造结果，也不能为了让测试通过而改断言掩盖源码问题。")
	}
	return strings.TrimSpace(sb.String())
}

// ResultCard 任务结束后回给心灵和前台的一张卡：结论、产物、缺什么、下次从哪接。
type ResultCard struct {
	TaskID      int64    `json:"task_id"`
	Verdict     string   `json:"verdict"` // done | partial | failed | blocked
	Deliverable string   `json:"deliverable,omitempty"`
	Title       string   `json:"title,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Artifacts   []string `json:"artifacts,omitempty"`
	Missing     []string `json:"missing,omitempty"`
	FailureCode string   `json:"failure_code,omitempty"`
	NextHint    string   `json:"next_hint,omitempty"`
	Checks      []string `json:"checks,omitempty"`
	Changes     []string `json:"changes,omitempty"`
}

// Encode 把结果卡压成 JSON 落到任务行。
func (c ResultCard) Encode() string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ParseResultCard 从任务行里解析结果卡；空串/坏 JSON 返回零值。
func ParseResultCard(raw string) ResultCard {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "{") {
		return ResultCard{}
	}
	var c ResultCard
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return ResultCard{}
	}
	return c
}

func normalizeRelPath(p string) string {
	p = strings.TrimSpace(filepath.ToSlash(p))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	return p
}

// normalizeDeliverablePath 同 normalizeRelPath，但保留目录末尾的 /。
func normalizeDeliverablePath(p string) string {
	p = strings.TrimSpace(filepath.ToSlash(p))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return ""
	}
	if strings.HasSuffix(p, "/") {
		return strings.TrimRight(p, "/") + "/"
	}
	return p
}

// isPlausibleDeliverable 判断一个交付物是不是"具体文件/目录"而不是一句需求描述。
// 模型经常把"10个实际项目文件"这种话填进 deliverables，验收时当然对不上；
// 通用规则：带扩展名的文件，或以 / 结尾的目录，才算交付物。
func isPlausibleDeliverable(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	if strings.HasSuffix(p, "/") {
		return strings.Trim(p, "/") != ""
	}
	base := filepath.Base(p)
	dot := strings.LastIndex(base, ".")
	if dot <= 0 || dot == len(base)-1 {
		return false
	}
	ext := base[dot+1:]
	if len(ext) > 8 {
		return false
	}
	for _, r := range ext {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// validateDeliverable 管住交付物落点：心灵写进 notes/，群委托写进自己的任务目录。
func validateDeliverable(p, origin string, taskID int64) error {
	if p == "" {
		return nil
	}
	if !isPlausibleDeliverable(p) {
		return fmt.Errorf("交付物要写成具体文件路径（带扩展名）或以 / 结尾的目录，收到的是 %s", p)
	}
	if strings.Contains(p, "..") {
		return fmt.Errorf("交付路径不能包含 ..")
	}
	isDir := strings.HasSuffix(p, "/")
	if !isDir {
		low := strings.ToLower(p)
		for _, bad := range []string{".exe", ".dll", ".bat", ".cmd", ".ps1", ".msi"} {
			if strings.HasSuffix(low, bad) {
				return fmt.Errorf("不能把可执行文件当交付物")
			}
		}
	}
	switch origin {
	case TaskOriginPsyche:
		if p == dirLifeNotes+"/" || p == dirLifeProjects+"/" {
			return fmt.Errorf("交付目录要给一个具体的名字，收到的是 %s", p)
		}
		if !strings.HasPrefix(p, dirLifeNotes+"/") && !strings.HasPrefix(p, dirLifeProjects+"/") {
			return fmt.Errorf("她自己的东西要放在 %s/ 或 %s/ 下，收到的是 %s", dirLifeNotes, dirLifeProjects, p)
		}
	case TaskOriginChat:
		if taskID <= 0 {
			// 入队时还不知道任务号；建好任务后由执行侧再核。
			return nil
		}
		prefix := fmt.Sprintf("%s/%d/", dirOfficeTasks, taskID)
		// 群委托的工作目录就是 office/tasks/<id>，写相对文件名也可以。
		if strings.Contains(p, "/") && !strings.HasPrefix(p, prefix) {
			return fmt.Errorf("群委托的交付物要在 %s 下，收到的是 %s", prefix, p)
		}
	}
	return nil
}

// legacyBrief 给没有工单的历史任务补一份最小工单，保证执行器仍然有明确边界。
func legacyBrief(origin string, goal, target string) TaskBrief {
	b := TaskBrief{
		Objective: strings.TrimSpace(goal),
		Mode:      TaskModeAuto,
	}
	if isPublicHTTPURL(target) {
		b.ReferenceURL = target
		b.Mode = TaskModeResearch
	}
	return b
}

// promoteDoneWhenInputs 把 done_when 里点名要"写进/更新"的已有输入文件提升为交付物。
// 只匹配 inputs 里真实存在的路径，不凭一段自然语言去猜新路径，避免把正常任务误判成缺交付物。
func promoteDoneWhenInputs(b *TaskBrief, origin string, taskID int64) {
	if b.Mode == TaskModeRead || b.Mode == TaskModeResearch || len(b.Inputs) == 0 {
		return
	}
	verbs := []string{"写进", "写入", "写到", "落到", "记到", "更新", "生成", "保存", "补到", "补进", "放在"}
	promoted := map[string]bool{}
	for _, want := range b.DoneWhen {
		if !containsAny(want, verbs) {
			continue
		}
		for _, tok := range doneWhenPathTokens(want) {
			for _, in := range b.Inputs {
				inNorm := normalizeRelPath(in)
				if inNorm == "" {
					continue
				}
				if inNorm != tok && !strings.HasSuffix(inNorm, "/"+tok) {
					continue
				}
				if containsString(b.Outputs, inNorm) || promoted[inNorm] {
					continue
				}
				if err := validateDeliverable(inNorm, origin, taskID); err != nil {
					continue
				}
				promoted[inNorm] = true
				b.Outputs = append(b.Outputs, inNorm)
			}
		}
	}
	if b.Deliverable == "" && len(b.Outputs) > 0 {
		b.Deliverable = b.Outputs[0]
	}
}

// doneWhenPathTokens 从一句完成标准里取像文件路径的词；只用于和已有 inputs 对齐。
func doneWhenPathTokens(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("，。；、（）()「」“”\"'", r)
	})
	var out []string
	for _, f := range fields {
		f = strings.Trim(f, ".,;:!?）)】]")
		if f == "" {
			continue
		}
		if strings.Contains(f, "/") || isPlausibleDeliverable(f) {
			out = append(out, normalizeRelPath(f))
		}
	}
	return out
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
