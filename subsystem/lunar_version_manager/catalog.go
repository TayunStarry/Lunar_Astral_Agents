package main

// ==== 内嵌模型链接表 ====
//
// 链接表随二进制编译（统一资源模块 assets_embed），运行时不联网取表。
// 每个条目声明「远程地址 → 程序根下的目标位置 → 大小 → SHA-256」，
// 下载完成后按大小与哈希校验，校验通过才改名落盘。

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"LunarSubsystem/AssetsEmbed"
)

type ModelCatalog struct {
	Schema   int          `yaml:"schema" json:"schema"`
	Source   string       `yaml:"source" json:"source"`
	Homepage string       `yaml:"homepage" json:"homepage"`
	Models   []ModelEntry `yaml:"models" json:"models"`
}

type ModelEntry struct {
	ID          string      `yaml:"id" json:"id"`
	Name        string      `yaml:"name" json:"name"`
	Vendor      string      `yaml:"vendor" json:"vendor"`
	Slot        string      `yaml:"slot" json:"slot"`
	SlotLabel   string      `yaml:"slot_label" json:"slotLabel"`
	Params      string      `yaml:"params" json:"params"`
	Quant       string      `yaml:"quant" json:"quant"`
	License     string      `yaml:"license" json:"license"`
	Recommended bool        `yaml:"recommended" json:"recommended"`
	Note        string      `yaml:"note" json:"note"`
	Files       []ModelFile `yaml:"files" json:"files"`
}

type ModelFile struct {
	Role   string `yaml:"role" json:"role"`
	URL    string `yaml:"url" json:"url"`
	Target string `yaml:"target" json:"target"`
	Size   int64  `yaml:"size" json:"size"`
	SHA256 string `yaml:"sha256" json:"sha256"`
	// AltSizes 是已知的等价本地量化版本大小（例如本地自备的 q4_k）。
	// 本地文件命中其中之一时视为已就绪，不强制按远端 SHA 重下覆盖。
	AltSizes []int64 `yaml:"alt_sizes,omitempty" json:"-"`
}

func loadModelCatalog() (*ModelCatalog, error) {
	raw, err := assets_embed.VersionManagerCatalog()
	if err != nil {
		return nil, fmt.Errorf("读取内嵌模型链接表失败: %w", err)
	}
	var cat ModelCatalog
	if err := yaml.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("解析内嵌模型链接表失败: %w", err)
	}
	if err := validateModelCatalog(&cat); err != nil {
		return nil, err
	}
	return &cat, nil
}

func validateModelCatalog(cat *ModelCatalog) error {
	if cat == nil || len(cat.Models) == 0 {
		return fmt.Errorf("模型链接表为空")
	}
	if cat.Schema != 1 {
		return fmt.Errorf("模型链接表 schema 不支持: %d", cat.Schema)
	}
	ids := map[string]bool{}
	targets := map[string]ModelFile{}
	for i := range cat.Models {
		m := &cat.Models[i]
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || ids[m.ID] {
			return fmt.Errorf("模型 id 为空或重复: %q", m.ID)
		}
		ids[m.ID] = true
		if strings.TrimSpace(m.Name) == "" {
			return fmt.Errorf("模型 %s 缺少名称", m.ID)
		}
		if len(m.Files) == 0 {
			return fmt.Errorf("模型 %s 没有文件", m.ID)
		}
		if m.SlotLabel == "" {
			m.SlotLabel = groupLabel(m.Slot)
		}
		for j := range m.Files {
			f := &m.Files[j]
			u, err := url.Parse(f.URL)
			if err != nil || u.Scheme != "https" || u.Host == "" {
				return fmt.Errorf("模型 %s 的下载地址必须是 https: %q", m.ID, f.URL)
			}
			target := filepath.ToSlash(filepath.Clean(f.Target))
			allowedPrefix := "local_data/models/"
			if m.Slot == "runtime" {
				allowedPrefix = "local_data/engine/"
			}
			if !strings.HasPrefix(target, allowedPrefix) || strings.Contains(target, "..") {
				return fmt.Errorf("模型 %s 的目标路径必须位于 %s 下: %q", m.ID, strings.TrimSuffix(allowedPrefix, "/"), f.Target)
			}
			// 多个模型共用同一份文件时允许重复登记 target（例如 Qwen3-VL 同时
			// 是独立视觉模型和 Qwen-Image 的文本编码器），但来源与校验信息必须一致。
			if prev, ok := targets[target]; ok {
				if prev.URL != f.URL || prev.Size != f.Size || !strings.EqualFold(prev.SHA256, f.SHA256) {
					return fmt.Errorf("模型目标路径重复且校验信息不一致: %s", target)
				}
			} else {
				targets[target] = *f
			}
			f.Target = target
			if f.Size <= 0 {
				return fmt.Errorf("模型 %s 的文件 %s 缺少大小", m.ID, target)
			}
			if len(f.SHA256) != 64 {
				return fmt.Errorf("模型 %s 的文件 %s 缺少 SHA-256", m.ID, target)
			}
			if strings.TrimSpace(f.Role) == "" {
				f.Role = "模型文件"
			}
		}
	}
	return nil
}

func (c *ModelCatalog) entry(id string) *ModelEntry {
	for i := range c.Models {
		if c.Models[i].ID == id {
			return &c.Models[i]
		}
	}
	return nil
}

func (m *ModelEntry) totalBytes() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// fileReadySize 判断本地文件大小是否与远端一致。
//
// 远端重打包可能产生极小差异（本地 Qwen3-VL 比 ModelScope 少 768 字节、
// mmproj 少 512 字节），只要相对误差不超过 0.01% 且绝对值不超过 1 MiB，
// 就视为同一份文件已就绪，避免把已有文件误判成「继续下载」甚至拼接损坏。
func fileReadySize(actual, expected int64) bool {
	if expected <= 0 {
		return actual > 0
	}
	if actual == expected {
		return true
	}
	diff := actual - expected
	if diff < 0 {
		diff = -diff
	}
	limit := expected / 10000
	if limit > 1<<20 {
		limit = 1 << 20
	}
	if limit < 1024 {
		limit = 1024
	}
	return diff <= limit
}

// fileMatches 判断本地大小是否命中远端大小或已知等价版本。
func fileMatches(actual int64, f ModelFile) bool {
	if fileReadySize(actual, f.Size) {
		return true
	}
	for _, alt := range f.AltSizes {
		if actual == alt {
			return true
		}
	}
	return false
}

// installed 判断条目是否全部就位（只比大小，哈希在下载/校验时处理）。
func (m *ModelEntry) installed(root string) bool {
	for _, f := range m.Files {
		abs, err := safeJoin(root, f.Target)
		if err != nil {
			return false
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() || !fileMatches(info.Size(), f) {
			return false
		}
	}
	return true
}

// installedBytes 已就位的字节数（用于进度与卡片展示）。
func (m *ModelEntry) installedBytes(root string) int64 {
	var n int64
	for _, f := range m.Files {
		abs, err := safeJoin(root, f.Target)
		if err != nil {
			continue
		}
		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			if info.Size() > f.Size || fileMatches(info.Size(), f) {
				n += f.Size
			} else {
				n += info.Size()
			}
		}
	}
	return n
}

// sourceLabelForURL 把下载地址归为界面上展示的来源标签。
func sourceLabelForURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch {
	case strings.Contains(host, "modelscope.cn"):
		return "ModelScope"
	case strings.Contains(host, "hf-mirror.com"):
		return "HuggingFace 镜像"
	case strings.Contains(host, "huggingface.co"):
		return "HuggingFace"
	default:
		return u.Host
	}
}

// targetDir 返回条目落盘目录（相对程序根）。
func (m *ModelEntry) targetDir() string {
	if len(m.Files) == 0 {
		return ""
	}
	return filepath.ToSlash(filepath.Dir(m.Files[0].Target))
}

// ModelFileDTO 是模型卡片里单个文件的界面数据。
type ModelFileDTO struct {
	Name         string `json:"name"`
	Target       string `json:"target"`
	Role         string `json:"role"`
	Size         int64  `json:"size"`
	Present      int64  `json:"presentBytes"`
	Ready        bool   `json:"ready"`
	Downloadable bool   `json:"downloadable"`
	External     bool   `json:"external"`
	LocalOnly    bool   `json:"localOnly"`
	Optional     bool   `json:"optional"`
	Source       string `json:"source"`
}

// ModelDTO 是模型库卡片的界面数据。
type ModelDTO struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Vendor       string         `json:"vendor"`
	Slot         string         `json:"slot"`
	SlotLabel    string         `json:"slotLabel"`
	Params       string         `json:"params"`
	Quant        string         `json:"quant"`
	License      string         `json:"license"`
	Recommended  bool           `json:"recommended"`
	Note         string         `json:"note"`
	FileCount    int            `json:"fileCount"`
	Bytes        int64          `json:"bytes"`
	Installed    bool           `json:"installed"`
	Present      int64          `json:"presentBytes"`
	TargetDir    string         `json:"targetDir"`
	Source       string         `json:"source"`
	Homepage     string         `json:"homepage"`
	Origin       string         `json:"origin"` // config（配置文件登记）/ catalog（可选扩展）
	Active       bool           `json:"active"`
	Kind         string         `json:"kind"`
	Downloadable bool           `json:"downloadable"`
	External     bool           `json:"external"`
	LocalOnly    bool           `json:"localOnly"`
	Location     string         `json:"location"`
	Files        []ModelFileDTO `json:"files"`
}

func (m *ModelEntry) dto(root, source, homepage string) ModelDTO {
	files := make([]ModelFileDTO, 0, len(m.Files))
	for _, f := range m.Files {
		abs, _ := safeJoin(root, f.Target)
		info, err := os.Stat(abs)
		ready := err == nil && !info.IsDir() && fileMatches(info.Size(), f)
		// 该函数只用于测试/兜底，简化处理：就绪或未就绪均按完整大小计。
		present := int64(0)
		if ready {
			present = f.Size
		}
		files = append(files, ModelFileDTO{
			Name: filepath.Base(f.Target), Target: f.Target, Role: f.Role,
			Size: f.Size, Present: present, Ready: ready, Downloadable: !ready,
			Source: sourceLabelForURL(f.URL),
		})
	}
	return ModelDTO{
		ID: m.ID, Name: m.Name, Vendor: m.Vendor, Slot: m.Slot, SlotLabel: m.SlotLabel,
		Params: m.Params, Quant: m.Quant, License: m.License, Recommended: m.Recommended,
		Note: m.Note, FileCount: len(m.Files), Bytes: m.totalBytes(),
		Installed: m.installed(root), Present: m.installedBytes(root),
		TargetDir: m.targetDir(), Source: source, Homepage: homepage,
		Origin: "catalog", Files: files,
	}
}

// modelSlots 返回界面筛选用的能力分组（按出现顺序）。
func (c *ModelCatalog) slots() []map[string]string {
	seen := map[string]bool{}
	var out []map[string]string
	for _, m := range c.Models {
		if seen[m.Slot] {
			continue
		}
		seen[m.Slot] = true
		out = append(out, map[string]string{"id": m.Slot, "label": m.SlotLabel})
	}
	return out
}
