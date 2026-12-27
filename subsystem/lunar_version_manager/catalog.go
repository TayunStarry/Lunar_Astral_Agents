package main

// ==== 内嵌模型链接表 ====
//
// 链接表随二进制编译（统一资源模块 assets_embed），作为离线基线；
// 模型库与下载流程会优先读取云端最新元数据，用「本地哈希 vs 云端哈希」
// 判定是否需要下载或升级，链接表过期不再阻断下载。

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
	// CloudVerified 表示 Size/SHA256 已由本次运行时云端元数据刷新，而非内嵌基线。
	CloudVerified bool `yaml:"-" json:"-"`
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

// installed 判断条目是否与云端哈希一致（全部文件本地哈希 == 云端 SHA-256）。
func (m *ModelEntry) installed(root string) bool {
	for _, f := range m.Files {
		abs, err := safeJoin(root, f.Target)
		if err != nil {
			return false
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			return false
		}
		sum, err := localFileHashSync(root, f.Target, abs, info)
		if err != nil || !strings.EqualFold(sum, f.SHA256) {
			return false
		}
	}
	return true
}

// installedBytes 已就绪的字节数（只统计与云端哈希一致的文件）。
func (m *ModelEntry) installedBytes(root string) int64 {
	var n int64
	for _, f := range m.Files {
		abs, err := safeJoin(root, f.Target)
		if err != nil {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			continue
		}
		if sum, ok := lookupLocalFileHash(root, f.Target, info); ok && strings.EqualFold(sum, f.SHA256) {
			n += f.Size
		}
	}
	return n
}

// entryFileReady 供 ModelEntry.dto 兜底展示使用。
func entryFileReady(root string, f ModelFile) bool {
	abs, err := safeJoin(root, f.Target)
	if err != nil {
		return false
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return false
	}
	sum, err := localFileHashSync(root, f.Target, abs, info)
	return err == nil && strings.EqualFold(sum, f.SHA256)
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
	Outdated     bool   `json:"outdated"`
	Verifying    bool   `json:"verifying"`
	Downloadable bool   `json:"downloadable"`
	External     bool   `json:"external"`
	LocalOnly    bool   `json:"localOnly"`
	Optional     bool   `json:"optional"`
	Source       string `json:"source"`
	LocalSHA256  string `json:"localSha256,omitempty"`
	CloudSHA256  string `json:"cloudSha256,omitempty"`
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
	Updatable    bool           `json:"updatable"`
	Verifying    bool           `json:"verifying"`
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
		ready := err == nil && !info.IsDir() && entryFileReady(root, f)
		present := int64(0)
		if ready {
			present = f.Size
		}
		files = append(files, ModelFileDTO{
			Name: filepath.Base(f.Target), Target: f.Target, Role: f.Role,
			Size: f.Size, Present: present, Ready: ready, Downloadable: !ready,
			Source: sourceLabelForURL(f.URL), CloudSHA256: f.SHA256,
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
