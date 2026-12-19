package main

import (
	"fmt"
	"os"
	"sort"
	"time"
)

// loadLedger 读取本地构建账本；不存在时返回空账本。
func loadLedger(root string) (*Ledger, error) {
	var led Ledger
	if err := readJSONFile(ledgerPath(root), &led); err != nil {
		if os.IsNotExist(err) {
			return &Ledger{Schema: 1}, nil
		}
		return nil, err
	}
	led.Schema = 1
	return &led, nil
}

func saveLedger(root string, led *Ledger) error {
	if len(led.Builds) > 200 {
		led.Builds = led.Builds[len(led.Builds)-200:]
	}
	return writeJSONAtomic(ledgerPath(root), led)
}

// recordBuild 追加一条构建记录并置为本地。
func recordBuild(root string, result *BuildResult) error {
	led, err := loadLedger(root)
	if err != nil {
		return err
	}
	result.Storage = "local"
	led.Builds = append(led.Builds, *result)
	return saveLedger(root, led)
}

// updateBuildStorage 更新账本中某次构建的存储状态（local / gitee）。
func updateBuildStorage(root string, result *BuildResult, storage string) {
	led, err := loadLedger(root)
	if err != nil {
		return
	}
	for i := range led.Builds {
		if led.Builds[i].BuildID == result.BuildID && led.Builds[i].Kind == result.Kind {
			led.Builds[i].Storage = storage
		}
	}
	_ = saveLedger(root, led)
}

// sortedBuilds 返回按构建时间倒序的账本副本。
func sortedBuilds(led *Ledger) []*BuildResult {
	if led == nil {
		return nil
	}
	out := make([]*BuildResult, 0, len(led.Builds))
	for i := range led.Builds {
		b := led.Builds[i]
		out = append(out, &b)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].BuiltAt > out[j].BuiltAt })
	return out
}

// fullBuilds 返回可作为差分基准的 full 构建（新→旧）。
func fullBuilds(led *Ledger) []*BuildResult {
	var out []*BuildResult
	for _, b := range sortedBuilds(led) {
		if b.Kind == "full" {
			out = append(out, b)
		}
	}
	return out
}

// appSnapshotBuilds 返回包含完整可执行层的构建（install / full，新→旧），
// 更新包只能以这类快照为基准；update 自身是增量包，不能作为下一版的基准。
func appSnapshotBuilds(led *Ledger) []*BuildResult {
	var out []*BuildResult
	for _, b := range sortedBuilds(led) {
		if b.Kind == "install" || b.Kind == "full" {
			out = append(out, b)
		}
	}
	return out
}

func readBuildManifest(root string, b *BuildResult) (*Manifest, error) {
	if b == nil {
		return nil, fmt.Errorf("缺少构建记录")
	}
	path := b.ManifestPath
	if path == "" {
		base := assetPrefix(b.Kind, b.Version)
		path = relativeTo(root, pathOrJoin(root, b.OutputDir, base+".manifest.json"))
	}
	if !isAbsPath(path) {
		path = pathOrJoin(root, "", path)
	}
	var m Manifest
	if err := readJSONFile(path, &m); err != nil {
		return nil, fmt.Errorf("读取基准清单失败: %w", err)
	}
	if m.Schema != updateSchema {
		return nil, fmt.Errorf("不支持的清单版本: %d", m.Schema)
	}
	return &m, nil
}

// loadManifestForBuild 读取差分基准清单（必须是完整包）。
func loadManifestForBuild(root string, b *BuildResult) (*Manifest, error) {
	m, err := readBuildManifest(root, b)
	if err != nil {
		return nil, err
	}
	if m.Kind != "full" {
		return nil, fmt.Errorf("差分基准必须是完整包清单，实际 %s", m.Kind)
	}
	return m, nil
}

// loadUpdateBaselineManifest 读取更新包基准清单（安装包或完整包，均包含完整可执行层）。
func loadUpdateBaselineManifest(root string, b *BuildResult) (*Manifest, error) {
	m, err := readBuildManifest(root, b)
	if err != nil {
		return nil, err
	}
	if m.Kind != "install" && m.Kind != "full" {
		return nil, fmt.Errorf("更新包基准必须是安装包或完整包，实际 %s", m.Kind)
	}
	return m, nil
}

func isAbsPath(p string) bool {
	return len(p) > 1 && (p[1] == ':' || p[0] == '/' || p[0] == '\\')
}

func pathOrJoin(root string, parts ...string) string {
	p := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if p == "" {
			p = part
		} else {
			p = p + string(os.PathSeparator) + part
		}
	}
	if root != "" && !isAbsPath(p) {
		p = root + string(os.PathSeparator) + p
	}
	return p
}

func nowRFC3339() string { return time.Now().Format(time.RFC3339) }
