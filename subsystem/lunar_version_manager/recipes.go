package main

// ==== 自由组合：内置预设与自定义配方 ====
//
// 一次打包由 Recipe 描述：若干 RecipeItem，每项是程序根下的一个文件或文件夹，
// 并带一个能力分组（group）。预设只是预填好的 Recipe；用户增删后即为 custom。
//
// 模型文件不参与打包：GGUF / safetensors / ONNX / PTH 与 local_data/models 一律
// 在枚举阶段排除，模型统一由「模型库」按内嵌链接表下载。

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var cudaRuntime = []string{"cublas64_13.dll", "cublasLt64_13.dll", "cudart64_13.dll"}

// presetOrder 五种正式包类型 + 自定义。每种类型的边界：
//
//	install 安装包  首次安装/修复：可执行层全量（主程序/管理器/APK/文档），不含引擎 DLL
//	update  更新包  基于上一版本的安装包或完整包，只收录可执行层新增/变化的文件
//	diff    差分包  基于指定完整包逐文件比较，可包含全部差异分组（引擎等非可执行内容仅本地）
//	patch   补丁包  仅主程序 exe 的紧急热修
//	full    完整包  离线完整交付（安装包 + 引擎含 CUDA + 扩展包），仅本地，同时作为更新/差分基准
//	custom  自定义组合
//
// 许可证全文通过统一资源模块嵌入主程序与版本管理器二进制，不再作为独立文件进入发布包。
var presetOrder = []string{"install", "update", "diff", "patch", "full", "custom"}

func presetLabel(id string) string {
	switch id {
	case "install":
		return "安装包"
	case "update":
		return "更新包"
	case "diff":
		return "差分包"
	case "patch":
		return "补丁包"
	case "full":
		return "完整包"
	case "custom":
		return "自定义组合"
	}
	return id
}

func kindLabel(kind string) string { return presetLabel(kind) }

// presetDescription 每种包的定位与适用场景（与发布策略保持一致）。
func presetDescription(id string) string {
	switch id {
	case "install":
		return "首次安装或修复：主程序、版本管理器、安卓客户端与文档；不含引擎 DLL，引擎由 ModelScope 运行库补齐；可发布到 Gitee。"
	case "update":
		return "在线升级：以上一版本的安装包或完整包为基准，仅收录可执行层新增或变化的文件；要求当前版本等于基准版本；可发布到 Gitee。"
	case "diff":
		return "精确差分：逐文件对比所选完整包基准，收录所有新增或变化的文件；要求当前版本等于基准版本；含引擎/扩展内容时仅本地交付。"
	case "patch":
		return "紧急热修：仅替换主程序 exe，体积最小；不要求基准版本；可发布到 Gitee。"
	case "full":
		return "离线完整交付：安装包内容 + 推理引擎（含 CUDA 运行库）+ 扩展包；仅保存在本地，并作为更新包与差分包的基准。"
	case "custom":
		return "从目录树自由挑选文件或文件夹；仅当内容全部属于可执行层（主程序/管理器/APK/文档）时允许发布到 Gitee。"
	}
	return ""
}

// presetMode 返回该类型的构建模式：diff 走精确差分，其余走配方/增量构建。
func presetMode(id string) string {
	if id == "diff" {
		return "diff"
	}
	return "full"
}

func isExecutableGroup(group string) bool {
	switch group {
	case "exe", "manager", "apk", "docs":
		return true
	}
	return false
}

// isExecutableScope 判断一组文件分组是否全部属于可执行层（Gitee 允许发布的边界）。
func isExecutableScope(scope []string) bool {
	if len(scope) == 0 {
		return false
	}
	for _, g := range scope {
		if !isExecutableGroup(g) {
			return false
		}
	}
	return true
}

// groupLabel 把内部分组名翻译成界面文案。
func groupLabel(group string) string {
	switch group {
	case "exe":
		return "主程序"
	case "apk":
		return "安卓客户端"
	case "manager":
		return "版本管理器"
	case "engine":
		return "推理引擎"
	case "docs":
		return "文档"
	case "extensions":
		return "扩展包"
	case "custom":
		return "其他"
	}
	if group == "" {
		return "其他"
	}
	return group
}

// groupOrder 界面中分组选择器的顺序。
var groupOrder = []string{"exe", "manager", "apk", "engine", "docs", "extensions", "custom"}

func engineInclude() []string {
	return []string{
		"*.dll", "ffmpeg.exe", "ffprobe.exe", "7z.exe",
		"copying.lgplv2.1", "copying.lgplv3", "license.md", "license.txt",
		"history.txt", "source.txt",
	}
}

func fileItem(path, group string, required bool) RecipeItem {
	return RecipeItem{Path: path, Kind: "file", Group: group, Required: required}
}

func dirItem(path, group string, include, exclude []string) RecipeItem {
	return RecipeItem{Path: path, Kind: "dir", Group: group, Include: include, Exclude: exclude}
}

// executableItems 可执行层配方：主程序、版本管理器、APK 与文档。
// 不含引擎 DLL、CUDA 运行库、扩展包与模型，是 Gitee 允许发布的全部内容边界。
func (cfg *ManagerConfig) executableItems() []RecipeItem {
	p := &cfg.Paths
	return []RecipeItem{
		fileItem(p.Exe, "exe", true),
		fileItem(p.Manager, "manager", false),
		fileItem(p.Apk, "apk", false),
		dirItem(p.DocsDir, "docs", nil, nil),
	}
}

// recipeForPreset 构造内置预设配方；custom 返回空配方。
func (cfg *ManagerConfig) recipeForPreset(preset string) *Recipe {
	r := &Recipe{Preset: preset}
	p := &cfg.Paths
	switch preset {
	case "install", "update":
		// 更新包同样按可执行层枚举，构建时会再与上一版本基准逐文件比对，只保留变化项。
		r.Items = cfg.executableItems()
	case "diff":
		// 差分包的比较源默认是完整包范围；scopeAll=false 时由调用方传入自定义组合。
		r.Items = append(cfg.executableItems(), []RecipeItem{
			dirItem(p.EngineDir, "engine", engineInclude(), nil),
			dirItem(p.ExtensionsDir, "extensions", nil, nil),
		}...)
	case "patch":
		r.Items = []RecipeItem{fileItem(p.Exe, "exe", true)}
	case "full":
		r.Items = append(cfg.executableItems(), []RecipeItem{
			dirItem(p.EngineDir, "engine", engineInclude(), nil),
			dirItem(p.ExtensionsDir, "extensions", nil, nil),
		}...)
	default:
		// custom：保持调用方已填写的 items
	}
	return r
}

// normalizeRecipe 归一化配方项：清理路径、补全默认值、去重、剔除模型资源。
func normalizeRecipe(r *Recipe) {
	if r == nil {
		return
	}
	seen := map[string]bool{}
	var items []RecipeItem
	for _, it := range r.Items {
		it.Path = filepath.ToSlash(filepath.Clean(strings.TrimSpace(it.Path)))
		if it.Path == "." || it.Path == "" || strings.HasPrefix(it.Path, "../") {
			continue
		}
		it.Kind = strings.ToLower(strings.TrimSpace(it.Kind))
		if it.Kind != "file" && it.Kind != "dir" {
			it.Kind = "file"
		}
		it.Group = strings.TrimSpace(it.Group)
		if it.Group == "" {
			it.Group = "custom"
		}
		if isModelAssetRel(it.Path) {
			continue
		}
		key := it.Kind + "\x00" + it.Path
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, it)
	}
	r.Items = items
}

// matchPatterns 按文件名（不区分大小写）匹配通配模式。
func matchPatterns(name string, patterns []string) bool {
	lower := strings.ToLower(name)
	for _, p := range patterns {
		if ok, _ := filepath.Match(strings.ToLower(p), lower); ok {
			return true
		}
	}
	return false
}

// passItemFilter 判断文件名是否通过某项的 Include / Exclude。
func passItemFilter(name string, it RecipeItem) bool {
	if len(it.Include) > 0 && !matchPatterns(name, it.Include) {
		return false
	}
	if len(it.Exclude) > 0 && matchPatterns(name, it.Exclude) {
		return false
	}
	return true
}

// modelAssetExts 不参与任何打包的模型权重扩展名。
var modelAssetExts = map[string]bool{
	".gguf":        true,
	".safetensors": true,
	".onnx":        true,
	".pth":         true,
}

// isModelAssetRel 判断相对路径是否是模型资源（模型改由模型库下载，不随包分发）。
func isModelAssetRel(rel string) bool {
	rel = strings.ToLower(filepath.ToSlash(rel))
	rel = strings.TrimPrefix(rel, "./")
	if rel == "local_data/models" || strings.HasPrefix(rel, "local_data/models/") {
		return true
	}
	return modelAssetExts[strings.ToLower(filepath.Ext(rel))]
}

// hardExcluded 任何包、任何上传都不允许出现的路径（令牌/日志/工作区/临时文件）。
func hardExcluded(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return true
	}
	return isHardExcludedRel(filepath.ToSlash(rel))
}

func isHardExcludedRel(rel string) bool {
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == "" || strings.HasPrefix(rel, "../") {
		return true
	}
	if isModelAssetRel(rel) {
		return true
	}
	lower := strings.ToLower(strings.TrimPrefix(rel, "./"))
	prefixes := []string{
		"local_data/config/", "local_data/logs/", ".update/", "environment/",
		".backup/", ".git/", "local_data/package/archive/",
	}
	for _, p := range prefixes {
		if lower == strings.TrimSuffix(p, "/") || strings.HasPrefix(lower, p) {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(rel))
	if strings.HasSuffix(base, ".log") || strings.HasSuffix(base, ".tmp") || strings.HasSuffix(base, ".part") ||
		strings.HasSuffix(base, ".bak") || strings.HasPrefix(base, ".lunar_package_manifest") {
		return true
	}
	switch base {
	case "version.json", "release.yaml",
		"version_manager.yaml", "lunar_update_applier.exe":
		return true
	}
	return false
}

// visibleInPicker 决定目录浏览与打包枚举是否展示某个相对路径。
func visibleInPicker(rel string) bool {
	return !isHardExcludedRel(rel)
}

// candidateFile 枚举阶段的一个候选文件（尚未哈希）。
type candidateFile struct {
	Path  string
	Group string
}

// collectRecipeFiles 枚举配方下的全部文件并应用安全硬排除与项级过滤。
func collectRecipeFiles(root string, recipe *Recipe) ([]candidateFile, []string, error) {
	if recipe == nil {
		return nil, nil, fmt.Errorf("配方为空")
	}
	normalizeRecipe(recipe)
	seen := map[string]bool{}
	var out []candidateFile
	var missing []string

	add := func(rel, group string) {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if seen[rel] || isHardExcludedRel(rel) {
			return
		}
		seen[rel] = true
		out = append(out, candidateFile{Path: rel, Group: group})
	}

	for _, it := range recipe.Items {
		abs, err := safeJoin(root, it.Path)
		if err != nil {
			if it.Required {
				return nil, nil, fmt.Errorf("组合项路径非法: %s", it.Path)
			}
			continue
		}
		info, err := os.Stat(abs)
		if err != nil {
			if it.Required {
				missing = append(missing, it.Path)
			}
			continue
		}
		if !info.IsDir() {
			if passItemFilter(filepath.Base(it.Path), it) {
				add(it.Path, it.Group)
			}
			continue
		}
		_ = filepath.WalkDir(abs, func(path string, d os.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel != it.Path && isHardExcludedRel(rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if isHardExcludedRel(rel) || !passItemFilter(d.Name(), it) {
				return nil
			}
			add(rel, it.Group)
			return nil
		})
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("缺少必需素材: %s", strings.Join(missing, "、"))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, missing, nil
}

// enumerateRecipe 枚举并哈希配方文件（返回带大小与 SHA-256 的清单项）。
func enumerateRecipe(root string, recipe *Recipe, report func(Progress)) ([]FileEntry, error) {
	if report == nil {
		report = func(Progress) {}
	}
	cands, _, err := collectRecipeFiles(root, recipe)
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("组合内没有可打包文件")
	}
	entries := make([]FileEntry, 0, len(cands))
	for i, c := range cands {
		abs, err := safeJoin(root, c.Path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("打包文件缺失: %s", c.Path)
		}
		if info.IsDir() {
			continue
		}
		sum, err := hashFileSHA256(abs)
		if err != nil {
			return nil, err
		}
		entries = append(entries, FileEntry{Path: c.Path, Group: c.Group, Size: info.Size(), SHA256: sum})
		report(Progress{Phase: "manifest", Done: i + 1, Total: len(cands), Percent: percent(i+1, len(cands)), Message: c.Path})
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("组合内没有可打包文件")
	}
	return entries, nil
}

// scopeOfEntries 按首次出现顺序汇总分组名。
func scopeOfEntries(entries []FileEntry) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		g := e.Group
		if g == "" {
			g = "custom"
		}
		if seen[g] {
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	return out
}

// needsRestart 包内若含 exe/dll（或主程序/引擎分组）则安装后需要重启主程序。
func needsRestart(entries []FileEntry) bool {
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Path))
		if ext == ".exe" || ext == ".dll" {
			return true
		}
		switch e.Group {
		case "exe", "manager", "engine":
			return true
		}
	}
	return false
}

// diffScopeGroups 全量差分的分组范围：完整包里会出现的内容。
var diffScopeGroups = map[string]bool{
	"exe": true, "manager": true, "apk": true, "engine": true,
	"docs": true, "extensions": true,
}

// diffRecipeForScope 构造差分比较用的源集合：
// scopeAll=true 用完整包预设并限制到 diffScopeGroups；false 用组合页当前配方。
func diffRecipeForScope(cfg *ManagerConfig, scopeAll bool, custom *Recipe) *Recipe {
	if scopeAll || custom == nil || len(custom.Items) == 0 {
		return cfg.recipeForPreset("full")
	}
	cp := &Recipe{Preset: "custom", Items: append([]RecipeItem(nil), custom.Items...)}
	return cp
}
