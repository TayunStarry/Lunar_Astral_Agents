package main

// ==== 在线更新：发布展开与选择 ====

import (
	"fmt"
	"strings"
)

// buildUpdateRows 把发布索引展开成包级列表（新版本在前，包级按安装优先顺序）。
func buildUpdateRows(releases []*UpdateRelease, current string) []UpdateRow {
	var rows []UpdateRow
	for _, rel := range releases {
		if !rel.Valid || rel.Index == nil {
			continue
		}
		pkgs := append([]PackageInfo(nil), rel.Index.Packages...)
		order := map[string]int{"diff": 0, "update": 1, "install": 2, "patch": 3}
		for i := 1; i < len(pkgs); i++ {
			for j := i; j > 0; j-- {
				oi, okI := order[pkgs[j].Kind]
				oj, okJ := order[pkgs[j-1].Kind]
				if !okI {
					oi = 9
				}
				if !okJ {
					oj = 9
				}
				if oi < oj {
					pkgs[j], pkgs[j-1] = pkgs[j-1], pkgs[j]
				} else {
					break
				}
			}
		}
		for i := range pkgs {
			p := pkgs[i]
			rows = append(rows, UpdateRow{Release: rel, Package: &p})
		}
	}
	return rows
}

// pickRow 解析包定位：latest | <version> | <version>/<kind>。
func pickRow(rows []UpdateRow, spec string) (*UpdateRow, error) {
	if len(rows) == 0 {
		return nil, fmt.Errorf("通道内没有可用发布包")
	}
	version, kind := "", ""
	parts := strings.SplitN(spec, "/", 2)
	version = parts[0]
	if len(parts) == 2 {
		kind = parts[1]
	}
	if version == "latest" || version == "" {
		for i := range rows {
			r := &rows[i]
			if kind != "" && r.Package.Kind != kind {
				continue
			}
			if kind == "" && (r.Package.Kind == "update" || r.Package.Kind == "diff") {
				return r, nil
			}
			if kind != "" {
				return r, nil
			}
		}
		return nil, fmt.Errorf("没有匹配的包: %s", spec)
	}
	for i := range rows {
		r := &rows[i]
		v := r.Package.VersionOf(r.Release)
		if v != version && r.Release.Tag != version {
			continue
		}
		if kind != "" && r.Package.Kind != kind {
			continue
		}
		return r, nil
	}
	return nil, fmt.Errorf("未找到包: %s", spec)
}

// PublishedAtText 发布时间文本。
func (r *UpdateRelease) PublishedAtText() string {
	if r.CreatedAt.IsZero() {
		return ""
	}
	return r.CreatedAt.Local().Format("2006-01-02")
}

func containsPreset(kind string) bool {
	for _, p := range presetOrder {
		if p == kind {
			return true
		}
	}
	return false
}
