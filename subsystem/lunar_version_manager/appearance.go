package main

// ==== 外观：主题与背景 ====
//
// 主题跟随系统 / 浅色 / 深色；背景支持内置预设（随二进制嵌入）与用户导入图片。
// 偏好写 local_data/config/version_manager_ui.json；导入图片存
// local_data/config/backgrounds/，只保留当前使用的一张。

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type Appearance struct {
	Schema         int    `json:"schema"`
	Theme          string `json:"theme"`      // system | light | dark
	Background     string `json:"background"` // preset:<id> | custom:<file> | none
	OnboardingDone bool   `json:"onboardingDone"`
}

type BackgroundPreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	File     string `json:"file"`
	Tone     string `json:"tone"` // light | dark
	Featured bool   `json:"featured"`
}

// backgroundPresets 内置背景：前两张是与主程序共用的星月之树（tree-water / tree-fire），
// 其余四张是版本管理器自带的轻量 SVG 预设。
var backgroundPresets = []BackgroundPreset{
	{ID: "tree-water", Name: "月泉之树", File: "tree-water.webp", Tone: "dark", Featured: true},
	{ID: "tree-fire", Name: "星火之树", File: "tree-fire.webp", Tone: "dark", Featured: true},
	{ID: "mist", Name: "晨雾", File: "mist.svg", Tone: "light"},
	{ID: "moonsea", Name: "月海", File: "moonsea.svg", Tone: "light"},
	{ID: "starfield", Name: "星野", File: "starfield.svg", Tone: "dark"},
	{ID: "ink", Name: "墨夜", File: "ink.svg", Tone: "dark"},
}

const defaultBackground = "preset:tree-water"

func appearancePath(root string) string {
	return filepath.Join(root, "local_data", "config", "version_manager_ui.json")
}

func backgroundsDir(root string) string {
	return filepath.Join(root, "local_data", "config", "backgrounds")
}

func defaultAppearance() Appearance {
	return Appearance{Schema: 1, Theme: "system", Background: defaultBackground}
}

func loadAppearance(root string) Appearance {
	a := defaultAppearance()
	data, err := os.ReadFile(appearancePath(root))
	if err != nil {
		return a
	}
	if err := json.Unmarshal(data, &a); err != nil {
		logf("[WARN] 外观配置损坏，使用默认值: %v", err)
		return defaultAppearance()
	}
	if a.Theme != "system" && a.Theme != "light" && a.Theme != "dark" {
		a.Theme = "system"
	}
	// 旧版本的默认背景是「晨雾」；升级后统一换到与主程序共用的月泉之树。
	if a.Background == "preset:mist" {
		a.Background = defaultBackground
	}
	if !validBackground(root, a.Background) {
		a.Background = "none"
	}
	return a
}

func saveAppearance(root string, a Appearance) error {
	a.Schema = 1
	return writeJSONAtomic(appearancePath(root), a)
}

func validBackground(root, value string) bool {
	if value == "none" || value == "" {
		return value == "none"
	}
	if strings.HasPrefix(value, "preset:") {
		id := strings.TrimPrefix(value, "preset:")
		for _, p := range backgroundPresets {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(value, "custom:") {
		name := strings.TrimPrefix(value, "custom:")
		return safeBackgroundName(name) && fileExists(filepath.Join(backgroundsDir(root), name))
	}
	return false
}

func safeBackgroundName(name string) bool {
	if name == "" || name != filepath.Base(name) || strings.Contains(name, "..") {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif"
}

// backgroundURL 返回界面可直接使用的背景地址；none 返回空串。
func backgroundURL(root string, a Appearance) string {
	if strings.HasPrefix(a.Background, "preset:") {
		id := strings.TrimPrefix(a.Background, "preset:")
		for _, p := range backgroundPresets {
			if p.ID == id {
				return "/backgrounds/preset/" + p.File
			}
		}
		return ""
	}
	if strings.HasPrefix(a.Background, "custom:") {
		name := strings.TrimPrefix(a.Background, "custom:")
		if safeBackgroundName(name) {
			return "/backgrounds/custom/" + name
		}
	}
	return ""
}

// saveUploadedBackground 校验并保存导入图片，返回新的背景值。
// 只保留当前一张导入图，避免配置目录无限增长。
func saveUploadedBackground(root string, fh *multipart.FileHeader) (string, error) {
	if fh.Size <= 0 || fh.Size > 24*1024*1024 {
		return "", fmt.Errorf("图片大小需在 24 MB 以内")
	}
	src, err := fh.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()

	head := make([]byte, 512)
	n, _ := io.ReadFull(src, head)
	head = head[:n]
	contentType := http.DetectContentType(head)
	var ext string
	switch contentType {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/webp":
		ext = ".webp"
	case "image/gif":
		ext = ".gif"
	default:
		return "", fmt.Errorf("仅支持 PNG / JPEG / WebP / GIF 图片")
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}

	dir := backgroundsDir(root)
	if err := ensureDir(dir); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "upload-*.part")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), src); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%x%s", h.Sum(nil)[:8], ext)
	dest := filepath.Join(dir, name)
	if err := os.Rename(tmpName, dest); err != nil {
		return "", err
	}

	// 清掉其它导入图，只保留当前这张
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() || e.Name() == name {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
	return "custom:" + name, nil
}
