package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

type projectMeta struct {
	WishID    int64    `json:"wish_id,omitempty"`
	GroupID   string   `json:"group_id,omitempty"` // 哪个群的项目：群内续做只认同一个群
	Title     string   `json:"title,omitempty"`
	CreatedAt int64    `json:"created_at"`
	UpdatedAt int64    `json:"updated_at,omitempty"`
	Test      []string `json:"test,omitempty"`  // argv，例如 ["go","test","./..."]
	Build     []string `json:"build,omitempty"` // argv，例如 ["go","build","./..."]
}

// projectsRootFor 项目放在哪：群聊委托 → office/projects；她自己发起的 → life/projects。
func projectsRootFor(origin string) string {
	if origin == TaskOriginChat {
		return dirOfficeProjects
	}
	return dirLifeProjects
}

// ensureProjectDir 让每个项目都有自己的目录：
// - 同一个愿望已经有项目目录就复用；
// - 新项目由办公自己新建一个唯一目录，并写 project.json 记录它属于哪个愿望；
// - 绝不把项目文件散落到别的地方。
func ensureProjectDir(base *Sandbox, projectsRoot string, wishID int64, objective, requested string) (string, error) {
	if base == nil {
		return "", fmt.Errorf("文件生活未启用")
	}
	projectsRoot = strings.TrimSuffix(normalizeRelPath(projectsRoot), "/")
	if projectsRoot == "" {
		projectsRoot = dirLifeProjects
	}
	requested = strings.TrimSuffix(normalizeRelPath(requested), "/")
	if requested != "" {
		if !strings.HasPrefix(requested, projectsRoot+"/") {
			return "", fmt.Errorf("项目目录要放在 %s/<名字> 下", projectsRoot)
		}
		if err := createProjectAt(base, requested, wishID, "", objective); err != nil {
			return "", err
		}
		return requested, nil
	}

	// 同一个愿望复用已有项目目录。
	if wishID > 0 {
		if dir := findProjectByWish(base, projectsRoot, wishID); dir != "" {
			return dir, nil
		}
	}

	slug := projectSlug(objective)
	suffix := time.Now().Format("20060102-150405")
	if wishID > 0 {
		suffix = fmt.Sprintf("%d", wishID)
	}
	dir := projectsRoot + "/" + slug + "-" + suffix
	for i := 2; i < 1000; i++ {
		abs, err := base.Resolve(dir)
		if err != nil {
			return "", err
		}
		if _, serr := os.Stat(abs); os.IsNotExist(serr) {
			break
		}
		dir = fmt.Sprintf("%s/%s-%s-%d", projectsRoot, slug, suffix, i)
	}
	if err := createProjectAt(base, dir, wishID, "", objective); err != nil {
		return "", err
	}
	return dir, nil
}

// ensureAutoProject auto 模式的项目目录：
// - 群聊委托：office/projects/<slug>-<时间>，project.json 记 group_id；
// - 她自己的：life/projects/<slug>-<时间>。
// - existing 指定了同一个根下的目录且归属匹配：复用。
func ensureAutoProject(base *Sandbox, origin, groupID, objective, existing string) (string, error) {
	if base == nil {
		return "", fmt.Errorf("文件生活未启用")
	}
	root := projectsRootFor(origin)
	projectGroup := ""
	if origin == TaskOriginChat {
		projectGroup = groupID
	}
	existing = strings.TrimSuffix(normalizeRelPath(existing), "/")
	if existing != "" && existing != "new" && strings.HasPrefix(existing, root+"/") {
		m := readProjectMetaAt(base, existing)
		match := false
		if origin == TaskOriginChat {
			match = m.GroupID == groupID && m.GroupID != ""
		} else {
			match = m.WishID > 0 || (m.GroupID == "" && m.Title != "")
		}
		if match {
			if err := createProjectAt(base, existing, m.WishID, m.GroupID, objective); err != nil {
				return "", err
			}
			touchProject(base, existing)
			return existing, nil
		}
	}
	slug := projectSlug(objective)
	suffix := time.Now().Format("20060102-150405")
	dir := root + "/" + slug + "-" + suffix
	for i := 2; i < 1000; i++ {
		abs, err := base.Resolve(dir)
		if err != nil {
			return "", err
		}
		if _, serr := os.Stat(abs); os.IsNotExist(serr) {
			break
		}
		dir = fmt.Sprintf("%s/%s-%s-%d", root, slug, suffix, i)
	}
	if err := createProjectAt(base, dir, 0, projectGroup, objective); err != nil {
		return "", err
	}
	return dir, nil
}

// readProjectMetaAt 读指定项目目录的 project.json（base 是 agent_home 根）。
func readProjectMetaAt(base *Sandbox, dir string) projectMeta {
	var m projectMeta
	if base == nil || dir == "" {
		return m
	}
	raw, err := base.ReadText(dir+"/project.json", 4000)
	if err != nil {
		return m
	}
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

// touchProject 给项目打上"最近做过"的时间，供群内续做时排序。
func touchProject(base *Sandbox, dir string) {
	if base == nil || dir == "" {
		return
	}
	m := readProjectMetaAt(base, dir)
	if m.Title == "" && m.CreatedAt == 0 {
		return
	}
	m.UpdatedAt = time.Now().Unix()
	if raw, err := json.MarshalIndent(m, "", "  "); err == nil {
		_, _, _ = base.WriteText(dir+"/project.json", string(raw)+"\n", false)
	}
}

// projectDirectory 列出可继续的项目：目录 + 标题 + 最近进度。
// 群聊只看同群的 office/projects；她自己的看 life/projects。
func projectDirectory(base *Sandbox, origin, groupID string, limit int) string {
	if base == nil {
		return ""
	}
	root := projectsRootFor(origin)
	if origin == TaskOriginChat && strings.TrimSpace(groupID) == "" {
		return ""
	}
	if limit <= 0 {
		limit = 8
	}
	list, err := base.ListDir(root, 200)
	if err != nil {
		return ""
	}
	type item struct {
		dir, title, progress string
		updated              int64
	}
	var items []item
	for _, e := range list {
		if !e.Dir {
			continue
		}
		m := readProjectMetaAt(base, e.Path)
		if origin == TaskOriginChat {
			if m.GroupID != groupID {
				continue
			}
		} else if m.GroupID != "" {
			// 群里的项目归办公，不混进她自己的生活清单。
			continue
		}
		progress := ""
		if raw, rerr := base.ReadText(e.Path+"/PROGRESS.md", 600); rerr == nil {
			lines := nonEmptyLines(raw)
			if len(lines) > 0 {
				progress = truncateRunes(lines[len(lines)-1], 60)
			}
		}
		updated := m.UpdatedAt
		if updated == 0 {
			updated = m.CreatedAt
		}
		items = append(items, item{dir: e.Path, title: m.Title, progress: progress, updated: updated})
	}
	if len(items) == 0 {
		return ""
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].updated > items[j].updated })
	var b strings.Builder
	for i, it := range items {
		if i >= limit {
			break
		}
		title := it.title
		if title == "" {
			title = "（没有标题）"
		}
		fmt.Fprintf(&b, "· %s 「%s」", it.dir, title)
		if it.progress != "" {
			b.WriteString("｜进度：" + it.progress)
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// localizeProjectInputs 把项目沙箱读不到的外部输入（如 life/notes/HANDOFF-58.md）
// 复制到项目的 notes/ 下，并把 Objective 里的原路径替换成项目内路径。
// 项目任务在独立沙箱里执行，父目录的交接文档直接读不到；模型会反复按原路径读、
// 白白烧预算（#57/#63/#64 都卡在找不到 HANDOFF-56/58）。
func localizeProjectInputs(base, sub *Sandbox, dir string, brief TaskBrief, taskID int64) TaskBrief {
	if base == nil || sub == nil {
		return brief
	}
	out := make([]string, 0, len(brief.Inputs))
	for _, raw := range brief.Inputs {
		rel := normalizeRelPath(raw)
		if rel == "" {
			continue
		}
		// 1) 本来就在项目里：换算成项目内相对路径。
		if strings.HasPrefix(rel, dir+"/") {
			if local := strings.TrimPrefix(rel, dir+"/"); local != "" && artifactOK(sub, local) {
				out = append(out, local)
			}
			continue
		}
		// 2) 已经是项目内相对路径：存在就保留。
		if !strings.HasPrefix(rel, "life/") && !strings.HasPrefix(rel, "office/") {
			if artifactOK(sub, rel) {
				out = append(out, rel)
			}
			continue
		}
		// 3) 外部文件：复制到项目 notes/，并替换工单里的原路径。
		data, rerr := base.ReadText(rel, 32*1024)
		if rerr != nil {
			logger.Sugar.Debugw("[心灵] 外部输入读不到，跳过", "path", rel, "error", rerr)
			continue
		}
		name := filepath.Base(rel)
		local := "notes/" + name
		if artifactOK(sub, local) {
			local = fmt.Sprintf("notes/%d-%s", taskID, name)
		}
		if _, _, werr := sub.WriteText(local, data, false); werr != nil {
			logger.Sugar.Warnw("[心灵] 外部输入复制失败", "path", rel, "error", werr)
			continue
		}
		brief.Objective = strings.ReplaceAll(brief.Objective, raw, local)
		brief.Objective = strings.ReplaceAll(brief.Objective, rel, local)
		logger.Sugar.Debugw("[心灵] 外部输入已复制进项目", "from", rel, "to", local)
		out = append(out, local)
	}
	brief.Inputs = out
	return brief
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func findProjectByWish(base *Sandbox, projectsRoot string, wishID int64) string {
	list, err := base.ListDir(projectsRoot, 100)
	if err != nil {
		return ""
	}
	for _, e := range list {
		if !e.Dir {
			continue
		}
		raw, rerr := base.ReadText(e.Path+"/project.json", 2000)
		if rerr != nil {
			continue
		}
		var m projectMeta
		if json.Unmarshal([]byte(raw), &m) == nil && m.WishID == wishID {
			return e.Path
		}
	}
	return ""
}

// readProjectMeta 读取项目根目录下的 project.json（项目会话的 box 已经是项目根）。
func readProjectMeta(box *Sandbox) projectMeta {
	var m projectMeta
	if box == nil {
		return m
	}
	raw, err := box.ReadText("project.json", 4000)
	if err != nil {
		return m
	}
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

// validateProjectCommand 只允许白名单里的解释器和子命令，argv 直调、不过 shell。
//
// 真实边界：argv 白名单只是"提示层"（防止模型随手拼出奇怪的 shell 命令），不是安全边界。
// runProjectCommand 走 runCommand（完整权限、无低完整性令牌），项目里的脚本仍能以宿主权限
// 读盘/联网/起子进程。低完整性令牌已评估为不可行：go/node 构建需要写 GOCACHE、
// node_modules 缓存和临时目录，低完整性令牌下这些写入会被系统拒绝，正常项目检查会大面积失败。
// 因此这里不假装拦住，启动告警与 SECURITY.md 明确写出"注入即可出沙箱"。
func validateProjectCommand(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("命令是空的")
	}
	for _, a := range argv {
		if strings.ContainsAny(a, "\x00\n\r") {
			return fmt.Errorf("命令参数里有非法字符")
		}
	}
	first := strings.ToLower(strings.TrimSpace(argv[0]))
	switch first {
	case "go":
		if len(argv) < 2 {
			return fmt.Errorf("go 命令缺少子命令")
		}
		switch argv[1] {
		case "test", "build", "vet":
			return nil
		}
		return fmt.Errorf("go 只允许 test/build/vet")
	case "npm":
		if len(argv) >= 2 && argv[1] == "test" {
			return nil
		}
		if len(argv) >= 3 && argv[1] == "run" {
			switch argv[2] {
			case "build", "test", "lint":
				return nil
			}
		}
		return fmt.Errorf("npm 只允许 test 或 run build/test/lint")
	case "node":
		if len(argv) < 2 {
			return fmt.Errorf("node 命令缺少参数")
		}
		if argv[1] == "--test" || argv[1] == "--check" {
			return nil
		}
		// 允许跑项目内的 .js 文件做冒烟检查；不允许 -e、绝对路径、..
		p := argv[1]
		if p == "-e" || filepath.IsAbs(p) || strings.Contains(p, "..") {
			return fmt.Errorf("node 只允许 --test/--check 或项目内 .js 文件")
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".js", ".mjs", ".cjs":
			return nil
		}
		return fmt.Errorf("node 只允许 --test/--check 或项目内 .js 文件")
	}
	return fmt.Errorf("不允许的命令：%s", argv[0])
}

// runProjectCommand 在项目根目录执行一条白名单命令，输出截断到 4000 字。
func runProjectCommand(ctx context.Context, box *Sandbox, argv []string) (string, error) {
	if box == nil {
		return "", fmt.Errorf("项目目录不可用")
	}
	if err := validateProjectCommand(argv); err != nil {
		return "", err
	}
	tool, err := lookPath(argv[0]+".exe", argv[0])
	if err != nil {
		// npm 在 Windows 下是 npm.cmd
		if tool2, err2 := lookPath(argv[0] + ".cmd"); err2 == nil {
			tool = tool2
		} else {
			return "", fmt.Errorf("机器上没有 %s", argv[0])
		}
	}
	out, cerr := runCommand(ctx, 120*time.Second, box.home, tool, argv[1:]...)
	if cerr != nil {
		return truncateCheckOutput(out, 4000), fmt.Errorf("项目检查没通过")
	}
	return truncateCheckOutput(out, 4000), nil
}

func createProjectAt(base *Sandbox, dir string, wishID int64, groupID, objective string) error {
	abs, err := base.Resolve(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	metaPath := dir + "/project.json"
	if _, serr := os.Stat(filepath.Join(abs, "project.json")); serr != nil {
		meta := projectMeta{WishID: wishID, GroupID: groupID, Title: cleanText(objective, 80), CreatedAt: time.Now().Unix()}
		raw, _ := json.MarshalIndent(meta, "", "  ")
		if _, _, werr := base.WriteText(metaPath, string(raw)+"\n", false); werr != nil {
			return werr
		}
	} else if groupID != "" {
		// 老项目没有所属群：第一次被群任务接上时补记，后续才能续做。
		if m := readProjectMetaAt(base, dir); m.GroupID == "" {
			m.GroupID = groupID
			if raw, err := json.MarshalIndent(m, "", "  "); err == nil {
				_, _, _ = base.WriteText(metaPath, string(raw)+"\n", false)
			}
		}
	}
	_, err = ensureProjectSkeleton(base, dir, objective)
	return err
}

func projectSlug(objective string) string {
	s := cleanText(objective, 30)
	s = strings.ReplaceAll(s, " ", "-")
	s = sanitizeName(s)
	s = strings.Trim(s, ".-_")
	if s == "" {
		s = "project"
	}
	return s
}

// ensureProjectSkeleton 保证项目有最小骨架：PROJECT.md / FEATURES.json / PROGRESS.md。
// 只补缺失的文件，不覆盖已有的；会话结束后会要求 FEATURES 和 PROGRESS 真的被更新。
func ensureProjectSkeleton(box *Sandbox, dir, objective string) ([]string, error) {
	if box == nil || strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	files := []struct {
		name    string
		content string
	}{
		{"PROJECT.md", "# 项目\n\n目标：" + cleanText(objective, 120) + "\n\n## 运行/测试\n- （在这里写构建、测试命令）\n"},
		{"FEATURES.json", "[]\n"},
		{"PROGRESS.md", "# 进度\n\n"},
	}
	var created []string
	for _, f := range files {
		rel := dir + "/" + f.name
		abs, err := box.Resolve(rel)
		if err != nil {
			return created, err
		}
		if _, serr := os.Stat(abs); serr == nil {
			continue
		}
		if _, _, werr := box.WriteText(rel, f.content, false); werr != nil {
			return created, werr
		}
		created = append(created, rel)
	}
	return created, nil
}

// projectRelativePaths 把工单里指向项目目录的路径改写成项目内相对路径；
// 指向别的项目/notes 的路径一律丢掉，避免串项目。
func projectRelativePaths(paths []string, dir string) []string {
	var out []string
	for _, p := range paths {
		p = normalizeDeliverablePath(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, dir+"/") {
			// 交付物就是项目目录本身（"life/projects/xxx/"）时，换算后是空字符串。
			// 空交付物没有任何验收含义，必须丢掉，否则会判成"交付物没通过验收："后面空着。
			if rel := strings.TrimPrefix(p, dir+"/"); rel != "" {
				out = append(out, rel)
			}
			continue
		}
		if strings.HasPrefix(p, "life/") || strings.HasPrefix(p, "office/") {
			continue
		}
		out = append(out, p)
	}
	return out
}

// sameProjectDir 判断目标路径是否落在交付物所属的项目目录里。
// 用在"工单只点名一个交付文件、但收尾还要更新 PROGRESS/HANDOFF"的场景。
func sameProjectDir(outs []string, target string) bool {
	target = normalizeRelPath(target)
	if target == "" {
		return false
	}
	for _, out := range outs {
		out = normalizeRelPath(out)
		for _, root := range []string{dirLifeProjects + "/", dirOfficeProjects + "/"} {
			if !strings.HasPrefix(out, root) {
				continue
			}
			rest := strings.TrimPrefix(out, root)
			slug := rest
			if i := strings.Index(slug, "/"); i >= 0 {
				slug = slug[:i]
			}
			if slug != "" && strings.HasPrefix(target, root+slug+"/") {
				return true
			}
		}
	}
	return false
}

func joinRootPrefix(prefix, dir string) string {
	prefix = strings.Trim(prefix, "/")
	dir = strings.Trim(dir, "/")
	if prefix == "" {
		return dir
	}
	return prefix + "/" + dir
}

func appendUniqueStrings(list []string, more ...string) []string {
	seen := map[string]bool{}
	for _, s := range list {
		seen[s] = true
	}
	for _, s := range more {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		list = append(list, s)
	}
	return list
}

func projectStepLine(created []string) []string {
	if len(created) == 0 {
		return nil
	}
	return []string{"计划·项目骨架已就绪：" + strings.Join(created, "、")}
}
