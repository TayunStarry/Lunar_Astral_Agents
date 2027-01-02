package main

// ==== 旧版模型文件自动整理 ====
//
// 客户电脑升级到新版后，模型可能仍停留在旧版目录布局（例如 primary_reasoning、
// image_generation、speech_generation、minimax_music3、forced_aligner）
// 或散落在 local_data/models 根目录。启动时按当前
// models.yaml 与内嵌模型目录的目标路径，把旧文件移动到新版期望的位置。
//
// 整理规则只做「移动」与「补齐目录」，不覆盖已存在的目标文件；发现冲突时
// 保留原文件并记录日志，确保任何客户数据都不会被静默删除或改写。

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// legacyModelDirAliases 旧版模型分类目录到当前分类目录的映射。
var legacyModelDirAliases = map[string]string{
	"primary_reasoning": "text-generation",
	"primary-reasoning": "text-generation",
	"light_reasoning":   "text-generation",
	"light-reasoning":   "text-generation",
	"lunar":             "text-generation",
	"minilunar":         "text-generation",
	"text_generation":   "text-generation",
	"image_generation":  "image-generation",
	"painter":           "image-generation",
	"speech_generation": "voice-generation",
	"voice_generation":  "voice-generation",
	"audio_transcriber": "voice-generation",
	"gpt_sovits":        "voice-generation",
	"music_generation":  "music-generation",
	"minimax_music3":    "music-generation",
	"video_generation":  "video-generation",
	"video-generation":  "video-generation",
	"minimax_h3":        "video-generation",
	"h3":                "video-generation",
	"forced_aligner":    "factor-generation",
	"forced-aligner":    "factor-generation",
	"factor_generation": "factor-generation",
	"text_embedding":    "factor-generation",
	"vocal_separator":   "factor-generation",
}

type canonicalModelTarget struct {
	abs  string
	rel  string
	base string
}

type ModelMoveRecord struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type ModelMoveConflict struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type ModelOrganizeResult struct {
	Dir           string              `json:"dir"`
	Exists        bool                `json:"exists"`
	Moved         int                 `json:"moved"`
	Conflicts     int                 `json:"conflicts"`
	MovedFiles    []ModelMoveRecord   `json:"movedFiles"`
	ConflictFiles []ModelMoveConflict `json:"conflictFiles"`
	Errors        []string            `json:"errors"`
}

func modelsDirDisplay(root, dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" {
		d = "local_data/models"
	}
	if filepath.IsAbs(d) {
		return filepath.ToSlash(filepath.Clean(d))
	}
	return path.Clean(strings.TrimPrefix(strings.ReplaceAll(d, `\`, "/"), "./"))
}

func modelsDirAbs(root, dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" {
		d = "local_data/models"
	}
	if filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(strings.ReplaceAll(d, `\`, "/"), "./")))
}

func isPathUnderDir(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// collectCanonicalModelTargets 汇总 models.yaml 与内嵌模型目录声明的模型目标路径。
func collectCanonicalModelTargets(root string, cfg *ManagerConfig, cat *ModelCatalog) []canonicalModelTarget {
	modelsAbs := modelsDirAbs(root, cfg.Paths.ModelsDir)
	seen := map[string]canonicalModelTarget{}
	add := func(target string) {
		t := strings.TrimSpace(target)
		if t == "" || isExternalModelPath(t) {
			return
		}
		t = strings.TrimPrefix(strings.ReplaceAll(t, `\`, "/"), "./")
		if t == "." || strings.HasPrefix(t, "../") || strings.HasPrefix(t, "/") {
			return
		}
		abs := filepath.Clean(filepath.Join(root, filepath.FromSlash(t)))
		if !isPathUnderDir(abs, modelsAbs) {
			return
		}
		rel, err := filepath.Rel(modelsAbs, abs)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return
		}
		rel = filepath.ToSlash(rel)
		seen[abs] = canonicalModelTarget{abs: abs, rel: rel, base: strings.ToLower(path.Base(rel))}
	}
	if cfgModels, err := loadAppModels(root); err == nil || os.IsNotExist(err) {
		for _, cm := range cfgModels {
			for _, ref := range cm.refs() {
				raw := strings.TrimSpace(ref.Value)
				if isExternalModelPath(raw) {
					continue
				}
				add(resolveLocalModelTarget(raw, cm.Model))
			}
		}
	}
	if cat != nil {
		for _, m := range cat.Models {
			for _, f := range m.Files {
				add(f.Target)
			}
		}
	}
	out := make([]canonicalModelTarget, 0, len(seen))
	for _, t := range seen {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out
}

func legacyModelDestRel(top, rest string, byBase map[string][]string, base string) string {
	// 优先按目标文件名匹配当前配置/模型目录声明的精确位置。
	if targets := byBase[base]; len(targets) == 1 {
		return targets[0]
	}
	if top == "" {
		return ""
	}
	topLower := strings.ToLower(top)
	if alias, ok := legacyModelDirAliases[topLower]; ok && alias != topLower {
		if rest == "" {
			return alias + "/" + base
		}
		return alias + "/" + rest
	}
	return ""
}

// organizeModelFiles 扫描模型目录并把旧位置/旧目录布局的模型文件移动到当前目标路径。
func organizeModelFiles(root string, cfg *ManagerConfig, cat *ModelCatalog) *ModelOrganizeResult {
	display := modelsDirDisplay(root, cfg.Paths.ModelsDir)
	modelsAbs := modelsDirAbs(root, cfg.Paths.ModelsDir)
	res := &ModelOrganizeResult{
		Dir:           display,
		MovedFiles:    []ModelMoveRecord{},
		ConflictFiles: []ModelMoveConflict{},
		Errors:        []string{},
	}
	info, err := os.Stat(modelsAbs)
	if err != nil || !info.IsDir() {
		return res
	}
	res.Exists = true

	targets := collectCanonicalModelTargets(root, cfg, cat)
	byBase := map[string][]string{}
	canonicalTops := map[string]bool{}
	for _, t := range targets {
		byBase[t.base] = append(byBase[t.base], t.rel)
		if i := strings.Index(t.rel, "/"); i > 0 {
			canonicalTops[t.rel[:i]] = true
		}
	}

	type localFile struct {
		abs string
		rel string
	}
	var files []localFile
	_ = filepath.WalkDir(modelsAbs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, err := filepath.Rel(modelsAbs, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "../") {
			return nil
		}
		if info, err := d.Info(); err != nil || !info.Mode().IsRegular() {
			return nil
		}
		files = append(files, localFile{abs: filepath.Clean(p), rel: rel})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })

	for _, f := range files {
		top, rest := "", f.rel
		if i := strings.Index(f.rel, "/"); i > 0 {
			top, rest = f.rel[:i], f.rel[i+1:]
		}
		base := strings.ToLower(path.Base(f.rel))
		destRel := legacyModelDestRel(top, rest, byBase, base)
		if destRel == "" {
			continue
		}
		destRel = path.Clean(destRel)
		destAbs := filepath.Join(modelsAbs, filepath.FromSlash(destRel))
		if samePath(f.abs, destAbs) {
			continue
		}
		if _, err := os.Stat(destAbs); err == nil {
			res.Conflicts++
			res.ConflictFiles = append(res.ConflictFiles, ModelMoveConflict{From: f.rel, To: destRel})
			continue
		} else if !os.IsNotExist(err) {
			res.Errors = append(res.Errors, "检查目标失败 "+destRel+": "+err.Error())
			continue
		}
		if err := os.MkdirAll(filepath.Dir(destAbs), 0o755); err != nil {
			res.Errors = append(res.Errors, "创建目录失败 "+destRel+": "+err.Error())
			continue
		}
		if err := os.Rename(f.abs, destAbs); err != nil {
			res.Errors = append(res.Errors, "移动失败 "+f.rel+" → "+destRel+": "+err.Error())
			continue
		}
		res.Moved++
		res.MovedFiles = append(res.MovedFiles, ModelMoveRecord{From: f.rel, To: destRel})
	}
	cleanupEmptyModelDirs(modelsAbs, canonicalTops)
	return res
}

func samePath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	return strings.EqualFold(ca, cb)
}

func cleanupEmptyModelDirs(modelsAbs string, canonicalTops map[string]bool) {
	var dirs []string
	_ = filepath.WalkDir(modelsAbs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == modelsAbs {
			return nil
		}
		dirs = append(dirs, p)
		return nil
	})
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		rel, err := filepath.Rel(modelsAbs, d)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if !strings.Contains(rel, "/") && canonicalTops[rel] {
			continue
		}
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) != 0 {
			continue
		}
		_ = os.Remove(d)
	}
}

func logModelOrganize(res *ModelOrganizeResult) {
	if res == nil {
		return
	}
	if !res.Exists {
		logf("[WARN] 模型目录不存在：%s", res.Dir)
		return
	}
	if res.Moved == 0 && res.Conflicts == 0 && len(res.Errors) == 0 {
		logf("[INFO] 模型目录整理完成：%s · 已是新版目录结构", res.Dir)
		return
	}
	logf("[INFO] 模型目录整理完成：%s · 迁移 %d 个文件 · 冲突跳过 %d 个", res.Dir, res.Moved, res.Conflicts)
	for _, m := range res.MovedFiles {
		logf("[INFO] 模型文件已整理：%s → %s", m.From, m.To)
	}
	for _, c := range res.ConflictFiles {
		logf("[WARN] 模型文件整理冲突，保留原文件：%s（目标 %s 已存在）", c.From, c.To)
	}
	for _, e := range res.Errors {
		logf("[WARN] 模型文件整理失败：%s", e)
	}
}
