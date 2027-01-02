package main

// ==== 内嵌许可证：清单与内容（供「开源许可」页面渲染查看） ====
//
// 许可证资源只随版本管理器分发：Go 侧经 assets_embed.LicensesFS / ReadLicense 读取，
// 前端不再直接拼接静态文件路径，而是从 /api/licenses 获取排序后的清单、
// 从 /api/licenses/{name} 获取原文后自行渲染。

import (
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"

	"LunarSubsystem/AssetsEmbed"
)

type licenseItemDTO struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Size     int    `json:"size"`
	Markdown bool   `json:"markdown"`
	Group    string `json:"group"`
}

type licenseContentDTO struct {
	licenseItemDTO
	Content string `json:"content"`
}

func licenseGroup(name string) string {
	switch name {
	case "LICENSE":
		return "project"
	case "PROVENANCE.md":
		return "provenance"
	default:
		return "third_party"
	}
}

func licenseMarkdown(name string) bool {
	return name == "LICENSE" || strings.HasSuffix(strings.ToLower(name), ".md")
}

// licenseTitle 为 Markdown 许可证提取首个一级标题作为展示名；其它文件直接以文件名展示。
func licenseTitle(name string, content []byte) string {
	if !licenseMarkdown(name) {
		return ""
	}
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return ""
}

func licenseGroupOrder(group string) int {
	switch group {
	case "project":
		return 0
	case "provenance":
		return 1
	default:
		return 2
	}
}

func listLicenses() ([]licenseItemDTO, error) {
	entries, err := fs.ReadDir(assets_embed.LicensesFS(), ".")
	if err != nil {
		return nil, err
	}
	items := make([]licenseItemDTO, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		data, readErr := assets_embed.ReadLicense(name)
		if readErr != nil {
			return nil, readErr
		}
		items = append(items, licenseItemDTO{
			Name:     name,
			Title:    licenseTitle(name, data),
			Size:     len(data),
			Markdown: licenseMarkdown(name),
			Group:    licenseGroup(name),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		gi, gj := licenseGroupOrder(items[i].Group), licenseGroupOrder(items[j].Group)
		if gi != gj {
			return gi < gj
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	return items, nil
}

// handleLicenses 返回内嵌许可证清单（项目许可 → 归属登记 → 第三方许可，同组按名称排序）。
func (a *App) handleLicenses(w http.ResponseWriter, r *http.Request) {
	items, err := listLicenses()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取内嵌许可证失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": items, "count": len(items)})
}

// handleLicenseContent 返回单个内嵌许可证的原文与渲染元数据。
func (a *App) handleLicenseContent(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" || name != path.Base(name) || name == "." || name == ".." {
		writeError(w, http.StatusBadRequest, "许可证名称非法")
		return
	}
	data, err := assets_embed.ReadLicense(name)
	if err != nil {
		writeError(w, http.StatusNotFound, "许可证文件不存在")
		return
	}
	writeJSON(w, http.StatusOK, licenseContentDTO{
		licenseItemDTO: licenseItemDTO{
			Name:     name,
			Title:    licenseTitle(name, data),
			Size:     len(data),
			Markdown: licenseMarkdown(name),
			Group:    licenseGroup(name),
		},
		Content: string(data),
	})
}
