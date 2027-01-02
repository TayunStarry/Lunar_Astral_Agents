package main

// ==== 模型清单合并 ====
//
// 模型库页面同时反映两类来源：
//   1. local_data/config/models.yaml 中登记的全部模型与文件（配置使用中）
//   2. 内嵌 coder 链接表里的可选扩展模型（未写入配置，可随时下载）
//
// 配置文件里的相对路径按程序根解析，裸文件名按主模型所在目录解析，
// 盘符绝对路径视为外部模型（只读状态，不参与下载）。

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type appModelsFile struct {
	Models []appModelConfig `yaml:"models"`
}

type appModelConfig struct {
	ID            string          `yaml:"id"`
	Kind          string          `yaml:"kind"`
	Model         string          `yaml:"model"`
	PLE           string          `yaml:"ple"`
	Mmproj        string          `yaml:"mmproj"`
	Reverse       string          `yaml:"reverse"`
	ExpertProfile string          `yaml:"expert_profile"`
	LLM           string          `yaml:"llm"`
	VAE           string          `yaml:"vae"`
	AudioVAE      string          `yaml:"audio_vae"`
	VideoUpscaler string          `yaml:"video_upscaler"`
	Upscale       string          `yaml:"upscale"`
	Codec         string          `yaml:"codec"`
	Depth         string          `yaml:"depth"`
	Cond          string          `yaml:"cond"`
	Dit           string          `yaml:"dit"`
	Vocoder       string          `yaml:"vocoder"`
	Draft         string          `yaml:"draft"`
	Studio        *appModelStudio `yaml:"studio"`
}

// appModelStudio 只读取模型库分类需要的 studio 能力声明（例如视频模型）。
type appModelStudio struct {
	Capabilities map[string]bool `yaml:"capabilities"`
}

func (c appModelConfig) isVideoModel() bool {
	return c.Kind == "video" || (c.Kind == "image" && c.Studio != nil && c.Studio.Capabilities["video"])
}

type configFileRef struct {
	Role  string
	Value string
}

func (c appModelConfig) refs() []configFileRef {
	all := []configFileRef{
		{"主模型", c.Model},
		{"主模型（专家分片）", c.PLE},
		{"视觉投影", c.Mmproj},
		{"反向理解模块", c.Reverse},
		{"专家索引", c.ExpertProfile},
		{"文本编码器", c.LLM},
		{"VAE", c.VAE},
		{"音频 VAE", c.AudioVAE},
		{"视频潜空间放大器", c.VideoUpscaler},
		{"超分模型", c.Upscale},
		{"音频编码器", c.Codec},
		{"RVQ 深度解码", c.Depth},
		{"条件编码器", c.Cond},
		{"扩散主干", c.Dit},
		{"声码器", c.Vocoder},
		{"投机草稿模型", c.Draft},
	}
	var out []configFileRef
	for _, ref := range all {
		v := strings.TrimSpace(ref.Value)
		if v != "" && !strings.EqualFold(v, "null") && v != "~" {
			out = append(out, configFileRef{Role: ref.Role, Value: v})
		}
	}
	return out
}

var kindInfo = map[string]struct{ Slot, Label string }{
	"vlm":      {"default_reasoning", "主力推理"},
	"llm":      {"default_reasoning", "主力推理"},
	"image":    {"default_render", "图像生成"},
	"video":    {"default_video", "视频生成"},
	"tts":      {"default_voice", "语音合成"},
	"music":    {"default_perform", "音乐生成"},
	"align":    {"default_aligner", "歌词对齐"},
	"asr":      {"default_aligner", "语音识别"},
	"separate": {"separate", "人声分离"},
	"tool":     {"default_tool", "工具槽位模型"},
	"runtime":  {"runtime", "推理引擎"},
}

func loadAppModels(root string) ([]appModelConfig, error) {
	file := filepath.Join(root, "local_data", "config", "models.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var doc appModelsFile
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("解析模型配置失败: %w", err)
	}
	out := make([]appModelConfig, 0, len(doc.Models))
	seen := map[string]bool{}
	for _, m := range doc.Models {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out, nil
}

// resolvedFile 是落盘文件与云端校验信息合并后的内部表示。
type resolvedFile struct {
	dto           ModelFileDTO
	url           string
	sha256        string
	cloudVerified bool
	abs           string
	rel           string // 仅本地相对文件有效（用于 downloadModelEntry）
}

type resolvedModel struct {
	dto   ModelDTO
	files []resolvedFile
	// downloadableFiles 仅包含有远端地址且尚未就绪的文件。
	downloadableFiles []ModelFile
}

func isExternalModelPath(raw string) bool {
	p := strings.TrimSpace(raw)
	if len(p) >= 2 && p[1] == ':' {
		c := p[0]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\\`)
}

// resolveLocalModelTarget 把配置里的相对路径规范成程序根下的斜杠相对路径。
// 裸文件名（如 MiniMax 的 depth/cond/dit/vocoder）按主模型所在目录解析。
func resolveLocalModelTarget(raw, modelRef string) string {
	p := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	p = strings.TrimPrefix(p, "./")
	if !strings.Contains(p, "/") {
		base := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(modelRef), `\`, "/"), "./")
		if dir := path.Dir(base); dir != "." && dir != "" {
			p = path.Join(dir, p)
		}
	}
	return path.Clean(p)
}

func statFile(abs string) (int64, bool) {
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}

func (a *App) resolveCatalogFile(f ModelFile) resolvedFile {
	f = a.effectiveModelFile(f)
	abs, err := safeJoin(a.root, f.Target)
	rf := resolvedFile{
		dto: ModelFileDTO{
			Name: filepath.Base(f.Target), Target: f.Target, Role: f.Role,
			Size: f.Size, Source: sourceLabelForURL(f.URL), CloudSHA256: f.SHA256,
		},
		url: f.URL, sha256: f.SHA256, cloudVerified: f.CloudVerified, abs: abs, rel: f.Target,
	}
	if err != nil {
		rf.abs = ""
		rf.dto.LocalOnly = true
		return rf
	}
	if info, ok := statFileInfo(abs); ok {
		if sum, cached := lookupLocalFileHash(a.root, f.Target, info); cached {
			rf.dto.LocalSHA256 = sum
			if strings.EqualFold(sum, f.SHA256) {
				rf.dto.Ready = true
				rf.dto.Present = f.Size
			} else {
				rf.dto.Outdated = true
			}
		} else {
			// 首次出现或文件已改动：后台计算哈希，界面先显示校验中。
			rf.dto.Verifying = true
			startBackgroundHashPrioritized(a.root, f.Target, abs, engineHashPriority(f.Target))
		}
	}
	rf.dto.Downloadable = !rf.dto.Ready && f.URL != ""
	return rf
}

func statFileInfo(abs string) (os.FileInfo, bool) {
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return nil, false
	}
	return info, true
}

func (a *App) resolveConfigRef(cm appModelConfig, ref configFileRef, srcByTarget map[string]ModelFile) (resolvedFile, bool) {
	raw := strings.TrimSpace(ref.Value)
	if isExternalModelPath(raw) {
		abs := filepath.FromSlash(strings.ReplaceAll(raw, `\`, "/"))
		rf := resolvedFile{
			dto: ModelFileDTO{
				Name: filepath.Base(abs), Target: strings.ReplaceAll(raw, `\`, "/"), Role: ref.Role,
				External: true, LocalOnly: true,
			},
			abs: abs,
		}
		if actual, ok := statFile(abs); ok {
			rf.dto.Size = actual
			rf.dto.Present = actual
			rf.dto.Ready = true
		}
		return rf, true
	}
	target := resolveLocalModelTarget(raw, cm.Model)
	if target == "." || target == "" || strings.HasPrefix(target, "../") || strings.HasPrefix(target, "/") {
		return resolvedFile{}, false
	}
	if src, ok := srcByTarget[target]; ok {
		return a.resolveCatalogFile(src), true
	}
	// 链接表里没有来源的文件：本地生成物（.strp）或随项目构建模型。
	abs, err := safeJoin(a.root, target)
	if err != nil {
		return resolvedFile{}, false
	}
	role := ref.Role
	optional := false
	if strings.HasSuffix(strings.ToLower(target), ".strp") {
		role = "专家索引（本地生成）"
		optional = true
	} else if strings.Contains(target, "factor-generation/") {
		role = "单文件分区模型（本地文件）"
	}
	rf := resolvedFile{
		dto: ModelFileDTO{
			Name: filepath.Base(target), Target: target, Role: role,
			LocalOnly: true, Optional: optional,
		},
		abs: abs, rel: target,
	}
	if actual, ok := statFile(abs); ok {
		rf.dto.Size = actual
		rf.dto.Present = actual
		rf.dto.Ready = true
	}
	return rf, true
}

func (a *App) resolveModels() []resolvedModel {
	if a == nil || a.catalog == nil {
		return nil
	}
	srcByTarget := map[string]ModelFile{}
	for _, m := range a.catalog.Models {
		for _, f := range m.Files {
			if _, ok := srcByTarget[f.Target]; !ok {
				srcByTarget[f.Target] = a.effectiveModelFile(f)
			}
		}
	}
	cfgModels, err := loadAppModels(a.root)
	if err != nil && !os.IsNotExist(err) {
		logf("[WARN] 读取模型配置文件失败，模型库仅显示内嵌可下载列表: %v", err)
	}
	usedCatalog := map[string]bool{}
	var out []resolvedModel

	for _, cm := range cfgModels {
		rm := resolvedModel{}
		rm.dto.ID = cm.ID
		rm.dto.Kind = cm.Kind
		rm.dto.Active = true
		rm.dto.Origin = "config"
		if entry := a.catalog.entry(cm.ID); entry != nil {
			rm.dto.Name, rm.dto.Vendor = entry.Name, entry.Vendor
			rm.dto.Slot, rm.dto.SlotLabel = entry.Slot, entry.SlotLabel
			rm.dto.Params, rm.dto.Quant = entry.Params, entry.Quant
			rm.dto.License, rm.dto.Recommended = entry.License, entry.Recommended
			rm.dto.Note = entry.Note
			rm.dto.Source, rm.dto.Homepage = a.catalog.Source, a.catalog.Homepage
			usedCatalog[entry.ID] = true
		} else {
			rm.dto.Name = cm.ID
			rm.dto.Vendor = "配置文件"
			slot, label := "other", "其他模型"
			if cm.isVideoModel() {
				slot, label = "default_video", "视频生成"
			} else if ki, ok := kindInfo[cm.Kind]; ok {
				slot, label = ki.Slot, ki.Label
			}
			rm.dto.Slot, rm.dto.SlotLabel = slot, label
			rm.dto.License = "按配置文件"
			rm.dto.Source, rm.dto.Homepage = a.catalog.Source, a.catalog.Homepage
		}

		seenTarget := map[string]bool{}
		for _, ref := range cm.refs() {
			rf, ok := a.resolveConfigRef(cm, ref, srcByTarget)
			if !ok || seenTarget[rf.dto.Target] {
				continue
			}
			seenTarget[rf.dto.Target] = true
			rm.files = append(rm.files, rf)
		}
		// 链接表为该模型登记的配套文件（例如 Qwen3 TTS 的分词器）。
		if entry := a.catalog.entry(cm.ID); entry != nil {
			for _, f := range entry.Files {
				if seenTarget[f.Target] {
					continue
				}
				seenTarget[f.Target] = true
				rm.files = append(rm.files, a.resolveCatalogFile(f))
			}
		}
		rm.finalize()
		out = append(out, rm)
	}

	// 链接表中的可选扩展模型（未出现在配置文件里）。
	for _, entry := range a.catalog.Models {
		if usedCatalog[entry.ID] {
			continue
		}
		rm := resolvedModel{}
		rm.dto.ID, rm.dto.Kind = entry.ID, entry.Slot
		rm.dto.Active = false
		rm.dto.Origin = "catalog"
		rm.dto.Name, rm.dto.Vendor = entry.Name, entry.Vendor
		rm.dto.Slot, rm.dto.SlotLabel = entry.Slot, entry.SlotLabel
		rm.dto.Params, rm.dto.Quant = entry.Params, entry.Quant
		rm.dto.License, rm.dto.Recommended = entry.License, entry.Recommended
		rm.dto.Note = entry.Note
		rm.dto.Source, rm.dto.Homepage = a.catalog.Source, a.catalog.Homepage
		seen := map[string]bool{}
		for _, f := range entry.Files {
			if seen[f.Target] {
				continue
			}
			seen[f.Target] = true
			rm.files = append(rm.files, a.resolveCatalogFile(f))
		}
		rm.finalize()
		out = append(out, rm)
	}
	// 按能力分组排序：运行库固定最前，其余按用途槽位顺序；同槽位内推荐模型优先，
	// 其次配置中已启用的模型，剩余保持配置与链接表原有顺序。
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := modelSlotRank(out[i].dto.Slot), modelSlotRank(out[j].dto.Slot)
		if ri != rj {
			return ri < rj
		}
		if out[i].dto.Recommended != out[j].dto.Recommended {
			return out[i].dto.Recommended
		}
		if out[i].dto.Active != out[j].dto.Active {
			return out[i].dto.Active
		}
		return false
	})
	return out
}

// modelSlotOrder 是模型列表与筛选项共用的槽位展示顺序。
var modelSlotOrder = []string{
	"runtime",
	"default_reasoning",
	"default_tool",
	"default_lite",
	"vision",
	"default_render",
	"default_video",
	"default_voice",
	"default_perform",
	"default_aligner",
	"separate",
}

func modelSlotRank(slot string) int {
	for i, s := range modelSlotOrder {
		if s == slot {
			return i
		}
	}
	return len(modelSlotOrder)
}

func (rm *resolvedModel) finalize() {
	rm.dto.Files = make([]ModelFileDTO, 0, len(rm.files))
	rm.dto.Bytes = 0
	rm.dto.Present = 0
	allRequiredReady := len(rm.files) > 0
	anyExternal, anyLocal := false, false
	anyDownloadable, anyUpdatable, anyVerifying := false, false, false
	for i := range rm.files {
		f := &rm.files[i]
		rm.dto.Files = append(rm.dto.Files, f.dto)
		rm.dto.Bytes += f.dto.Size
		rm.dto.Present += f.dto.Present
		if f.dto.External {
			anyExternal = true
		} else {
			anyLocal = true
		}
		if !f.dto.Optional {
			if !f.dto.Ready {
				allRequiredReady = false
			}
			if f.dto.Outdated {
				anyUpdatable = true
			}
			if f.dto.Verifying {
				anyVerifying = true
			}
		}
		if f.url != "" && !f.dto.Ready {
			anyDownloadable = true
			rm.downloadableFiles = append(rm.downloadableFiles, ModelFile{
				Role: f.dto.Role, URL: f.url, Target: f.rel, Size: f.dto.Size, SHA256: f.sha256,
				CloudVerified: f.cloudVerified,
			})
		}
	}
	if rm.dto.Present > rm.dto.Bytes {
		rm.dto.Present = rm.dto.Bytes
	}
	rm.dto.FileCount = len(rm.files)
	rm.dto.Installed = allRequiredReady
	rm.dto.Updatable = anyUpdatable
	rm.dto.Verifying = anyVerifying
	rm.dto.Downloadable = anyDownloadable
	rm.dto.External = anyExternal && !anyLocal
	rm.dto.LocalOnly = !anyDownloadable && !rm.dto.External
	if len(rm.files) > 0 {
		dir := path.Dir(rm.files[0].dto.Target)
		if rm.dto.External {
			rm.dto.Location = "外部位置：" + dir
		} else {
			rm.dto.TargetDir = dir
			rm.dto.Location = dir
		}
	}
}

func (rm *resolvedModel) toDTO() ModelDTO { return rm.dto }

func (rm *resolvedModel) downloadEntry() *ModelEntry {
	if rm == nil || len(rm.downloadableFiles) == 0 {
		return nil
	}
	entry := &ModelEntry{ID: rm.dto.ID, Name: rm.dto.Name, Slot: rm.dto.Slot, SlotLabel: rm.dto.SlotLabel}
	seen := map[string]bool{}
	for _, f := range rm.downloadableFiles {
		if seen[f.Target] {
			continue
		}
		seen[f.Target] = true
		entry.Files = append(entry.Files, f)
	}
	return entry
}

// modelSlotsFrom 根据合并后的模型列表生成筛选分组；常用能力按固定顺序靠前，
// 其余分组保持出现顺序。
func modelSlotsFrom(list []ModelDTO) []map[string]string {
	labels := map[string]string{}
	var seen []string
	for _, m := range list {
		if m.Slot == "" {
			continue
		}
		if _, ok := labels[m.Slot]; !ok {
			labels[m.Slot] = m.SlotLabel
			seen = append(seen, m.Slot)
		}
	}
	ordered := make([]string, 0, len(seen))
	used := map[string]bool{}
	for _, id := range modelSlotOrder {
		if _, ok := labels[id]; ok {
			ordered = append(ordered, id)
			used[id] = true
		}
	}
	for _, id := range seen {
		if !used[id] {
			ordered = append(ordered, id)
		}
	}
	out := make([]map[string]string, 0, len(ordered))
	for _, id := range ordered {
		out = append(out, map[string]string{"id": id, "label": labels[id]})
	}
	return out
}

func (a *App) modelsReadyCount() (ready, total int) {
	for _, rm := range a.resolveModels() {
		total++
		if rm.dto.Installed {
			ready++
		}
	}
	return ready, total
}
