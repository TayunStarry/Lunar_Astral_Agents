package main

// ==== 发布前自动清理 ====
//
// Gitee 仓库有 1 GB 容量限制，且新架构下只承载可执行文件层。每次上传前按以下规则
// 先清理仓库，再上传本次产物：
//   1. 旧 schema（缺少 release.json / schema != 当前版本）的发布整体删除；
//   2. 每个通道只保留最近 keep_versions 个版本（当前发布目标始终保留）；
//   3. 保留版本内，含引擎/扩展等非可执行内容的包、基准版本已不在保留窗口内的
//      更新包/差分包全部删除；
//   4. 若清理后仍超出配额，继续从最旧的保留版本开始删除，直到本次上传可以容纳；
//      如果删到只剩本次发布仍放不下，则不执行任何删除并直接报错。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type cleanupRelease struct {
	ID         int64
	Tag        string
	ChannelID  string
	Index      *ReleaseIndex
	Compatible bool
	Assets     []giteeAsset
}

type cleanupInput struct {
	Releases      []cleanupRelease
	Channels      []ChannelConfig
	TargetChannel string
	TargetVersion string
	IncomingKind  string
	IncomingBase  string
	KeepVersions  int
	QuotaBytes    int64
	IncomingBytes int64
}

type cleanupPlan struct {
	DeleteReleaseIDs []int64
	DeleteReleases   []string
	DeleteAssets     map[int64][]giteeAsset
	Rewrites         map[int64]*ReleaseIndex
	RemovedPackages  []string
	KeptReleases     []string
	FreedBytes       int64
	RemainingBytes   int64
	ProjectedBytes   int64
}

type cleanupEval struct {
	kept            []cleanupRelease
	deletedWhole    map[int64]cleanupRelease
	deleteAssetByID map[int64]map[int64]giteeAsset
	rewrites        map[int64]*ReleaseIndex
	removedPackages []string
	freed           int64
}

func cleanupAssetTotal(assets []giteeAsset) int64 {
	var n int64
	for _, a := range assets {
		n += a.Size
	}
	return n
}

func cloneReleaseIndex(idx *ReleaseIndex) *ReleaseIndex {
	if idx == nil {
		return nil
	}
	cp := *idx
	cp.Packages = append([]PackageInfo(nil), idx.Packages...)
	return &cp
}

func channelForTag(channels []ChannelConfig, tag string) (string, *ChannelConfig) {
	for i := range channels {
		ch := &channels[i]
		if strings.TrimSpace(ch.TagRegex) == "" {
			continue
		}
		re, err := regexp.Compile(ch.TagRegex)
		if err != nil {
			continue
		}
		if re.MatchString(tag) {
			return ch.ID, ch
		}
	}
	return "", nil
}

func prevKeptVersion(versions []string, version string) string {
	prev := ""
	for _, v := range versions {
		if CompareTagNatural(v, version) >= 0 {
			break
		}
		prev = v
	}
	return prev
}

func releaseVersionsByChannel(active []cleanupRelease) map[string][]string {
	sets := map[string]map[string]bool{}
	for _, rel := range active {
		if sets[rel.ChannelID] == nil {
			sets[rel.ChannelID] = map[string]bool{}
		}
		sets[rel.ChannelID][rel.Tag] = true
	}
	out := map[string][]string{}
	for ch, set := range sets {
		var vs []string
		for v := range set {
			vs = append(vs, v)
		}
		sort.Slice(vs, func(i, j int) bool { return CompareTagNatural(vs[i], vs[j]) < 0 })
		out[ch] = vs
	}
	return out
}

func packageKindAllowedOnGitee(kind string) bool {
	switch kind {
	case "install", "update", "patch", "diff", "custom":
		return true
	}
	return false
}

func packageMatchesAsset(pkg PackageInfo, name string) bool {
	if strings.EqualFold(name, pkg.ManifestAsset) {
		return true
	}
	for _, v := range pkg.Volumes {
		if strings.EqualFold(name, v.Name) {
			return true
		}
	}
	if pkg.AssetPrefix != "" && strings.HasPrefix(strings.ToLower(name), strings.ToLower(pkg.AssetPrefix)+".") {
		return true
	}
	return false
}

// evaluateCleanup 在给定保留版本集合内计算包级清理结果；若某发布删空则继续迭代，
// 以便更新序列的基准版本随前一个发布被删除而失效时一并清理。
func evaluateCleanup(input cleanupInput, active []cleanupRelease) cleanupEval {
	final := cleanupEval{
		deletedWhole:    map[int64]cleanupRelease{},
		deleteAssetByID: map[int64]map[int64]giteeAsset{},
		rewrites:        map[int64]*ReleaseIndex{},
	}
	cur := append([]cleanupRelease(nil), active...)
	for pass := 0; pass < 12; pass++ {
		versions := releaseVersionsByChannel(cur)
		versionSet := map[string]map[string]bool{}
		for ch, vs := range versions {
			versionSet[ch] = map[string]bool{}
			for _, v := range vs {
				versionSet[ch][v] = true
			}
		}
		var next []cleanupRelease
		changed := false
		partial := map[int64]map[int64]giteeAsset{}
		rewrites := map[int64]*ReleaseIndex{}
		for _, rel := range cur {
			if rel.Index == nil {
				final.deletedWhole[rel.ID] = rel
				changed = true
				continue
			}
			prev := prevKeptVersion(versions[rel.ChannelID], rel.Tag)
			var keptPkgs []PackageInfo
			for _, pkg := range rel.Index.Packages {
				keep := packageKindAllowedOnGitee(pkg.Kind) && isExecutableScope(pkg.Scope)
				if keep && pkg.Kind == "update" {
					keep = prev != "" && pkg.BaseVersion == prev
				}
				if keep && pkg.Kind == "diff" {
					keep = pkg.BaseVersion != "" && versionSet[rel.ChannelID][pkg.BaseVersion]
				}
				if keep && rel.ChannelID == input.TargetChannel && rel.Tag == input.TargetVersion && pkg.Kind == input.IncomingKind {
					// 本次上传会替换同类型的旧包
					keep = false
				}
				if !keep {
					final.removedPackages = append(final.removedPackages, rel.Tag+":"+pkg.Kind)
					continue
				}
				keptPkgs = append(keptPkgs, pkg)
			}
			if len(keptPkgs) == 0 {
				final.deletedWhole[rel.ID] = rel
				changed = true
				continue
			}
			var toDelete []giteeAsset
			for _, a := range rel.Assets {
				if strings.EqualFold(a.Name, "release.json") {
					continue
				}
				used := false
				for _, pkg := range keptPkgs {
					if packageMatchesAsset(pkg, a.Name) {
						used = true
						break
					}
				}
				if !used {
					toDelete = append(toDelete, a)
				}
			}
			if len(toDelete) > 0 {
				partial[rel.ID] = map[int64]giteeAsset{}
				for _, a := range toDelete {
					partial[rel.ID][a.ID] = a
				}
			}
			if len(keptPkgs) != len(rel.Index.Packages) {
				idx := cloneReleaseIndex(rel.Index)
				idx.Packages = keptPkgs
				rewrites[rel.ID] = idx
			}
			next = append(next, rel)
		}
		if !changed {
			final.kept = next
			final.deleteAssetByID = partial
			final.rewrites = rewrites
			break
		}
		cur = next
	}
	// 统计被删资产释放的字节
	for _, rel := range final.deletedWhole {
		final.freed += cleanupAssetTotal(rel.Assets)
	}
	for _, assets := range final.deleteAssetByID {
		for _, a := range assets {
			final.freed += a.Size
		}
	}
	return final
}

func pickOldestCleanupCandidate(list []cleanupRelease, targetChannel, targetVersion, protectedBase string) int {
	best := -1
	bestSame := false
	for i, rel := range list {
		if rel.ChannelID == targetChannel && rel.Tag == targetVersion {
			continue
		}
		if protectedBase != "" && rel.ChannelID == targetChannel && rel.Tag == protectedBase {
			continue
		}
		same := rel.ChannelID == targetChannel
		if best < 0 {
			best = i
			bestSame = same
			continue
		}
		if same != bestSame {
			if same {
				best = i
				bestSame = true
			}
			continue
		}
		if CompareTagNatural(rel.Tag, list[best].Tag) < 0 {
			best = i
		}
	}
	return best
}

// planReleaseCleanup 纯函数：根据当前仓库发布列表计算清理动作与配额投影。
func planReleaseCleanup(in cleanupInput) (*cleanupPlan, error) {
	if in.KeepVersions <= 0 {
		in.KeepVersions = 1
	}
	var totalUsed int64
	var compatible []cleanupRelease
	initialDeletes := map[int64]cleanupRelease{}
	for _, rel := range in.Releases {
		totalUsed += cleanupAssetTotal(rel.Assets)
		if rel.ChannelID == "" {
			rel.Compatible = false
		}
		if rel.ChannelID == "" || !rel.Compatible || rel.Index == nil {
			initialDeletes[rel.ID] = rel
			continue
		}
		compatible = append(compatible, rel)
	}

	// 保留窗口：当前通道始终给本次发布预留一个名额。
	existingByCh := map[string][]string{}
	for _, rel := range compatible {
		existingByCh[rel.ChannelID] = append(existingByCh[rel.ChannelID], rel.Tag)
	}
	keepTags := map[string]map[string]bool{}
	for _, ch := range in.Channels {
		set := map[string]bool{}
		vers := existingByCh[ch.ID]
		sort.Slice(vers, func(i, j int) bool { return CompareTagNatural(vers[i], vers[j]) > 0 })
		if ch.ID == in.TargetChannel {
			set[in.TargetVersion] = true
		}
		for _, v := range vers {
			if len(set) >= in.KeepVersions {
				break
			}
			if ch.ID == in.TargetChannel && v == in.TargetVersion {
				continue
			}
			set[v] = true
		}
		keepTags[ch.ID] = set
	}
	// 本次上传的是更新包时，其基准版本必须成为目标版本的前一个保留版本：
	// 即便保留窗口很紧（例如 keep_versions=1）也不能把基准版本清掉。
	protectedBase := ""
	if in.IncomingKind == "update" && strings.TrimSpace(in.IncomingBase) != "" {
		for _, v := range existingByCh[in.TargetChannel] {
			if v == in.IncomingBase {
				protectedBase = v
				break
			}
		}
	}
	if protectedBase != "" && keepTags[in.TargetChannel] != nil {
		set := keepTags[in.TargetChannel]
		for v := range set {
			if v != in.TargetVersion && CompareTagNatural(v, protectedBase) > 0 && CompareTagNatural(v, in.TargetVersion) < 0 {
				delete(set, v)
			}
		}
		set[protectedBase] = true
	}

	var active []cleanupRelease
	for _, rel := range compatible {
		if keepTags[rel.ChannelID] != nil && keepTags[rel.ChannelID][rel.Tag] {
			active = append(active, rel)
		} else {
			initialDeletes[rel.ID] = rel
		}
	}

	// 迭代计算包级清理（可能因序列失效继续删空发布）。
	forcedDeleted := map[int64]cleanupRelease{}
	for id, rel := range initialDeletes {
		forcedDeleted[id] = rel
	}
	var eval cleanupEval
	for pass := 0; pass < 50; pass++ {
		eval = evaluateCleanup(in, active)
		for id, rel := range eval.deletedWhole {
			forcedDeleted[id] = rel
		}
		// 移除被删空的发布（evaluate 已通过 kept 返回剩余列表）
		active = eval.kept
		if len(active) == 0 {
			break
		}
		used := totalUsed - func() int64 {
			var n int64
			for _, rel := range forcedDeleted {
				n += cleanupAssetTotal(rel.Assets)
			}
			return n
		}() - eval.freed
		if in.QuotaBytes <= 0 || used+in.IncomingBytes <= in.QuotaBytes {
			break
		}
		idx := pickOldestCleanupCandidate(active, in.TargetChannel, in.TargetVersion, protectedBase)
		if idx < 0 {
			break
		}
		removed := active[idx]
		forcedDeleted[removed.ID] = removed
		active = append(active[:idx], active[idx+1:]...)
	}

	// 最终评估一次（确保重写索引与删除资产与最终保留列表一致）。
	eval = evaluateCleanup(in, active)
	for id, rel := range eval.deletedWhole {
		forcedDeleted[id] = rel
	}
	active = eval.kept
	if protectedBase != "" {
		hasBase := false
		for _, rel := range active {
			if rel.ChannelID == in.TargetChannel && rel.Tag == protectedBase {
				hasBase = true
				break
			}
		}
		if !hasBase {
			return nil, fmt.Errorf("更新包的基准版本 %s 没有可保留的可执行包，无法保持更新序列连续", protectedBase)
		}
	}

	var freedForced int64
	for _, rel := range forcedDeleted {
		freedForced += cleanupAssetTotal(rel.Assets)
	}
	remaining := totalUsed - freedForced - eval.freed
	if remaining < 0 {
		remaining = 0
	}
	projected := remaining + in.IncomingBytes
	if in.QuotaBytes > 0 && projected > in.QuotaBytes {
		return nil, fmt.Errorf("清理旧版本后仍超出 Gitee 容量：保留 %s + 本次 %s > 上限 %s，请降低分卷体积或调高仓库配额",
			humanBytes(remaining), humanBytes(in.IncomingBytes), humanBytes(in.QuotaBytes))
	}

	plan := &cleanupPlan{
		DeleteAssets:    map[int64][]giteeAsset{},
		Rewrites:        eval.rewrites,
		RemovedPackages: eval.removedPackages,
		FreedBytes:      freedForced + eval.freed,
		RemainingBytes:  remaining,
		ProjectedBytes:  projected,
	}
	for id, rel := range forcedDeleted {
		plan.DeleteReleaseIDs = append(plan.DeleteReleaseIDs, id)
		plan.DeleteReleases = append(plan.DeleteReleases, rel.Tag)
	}
	sort.Slice(plan.DeleteReleaseIDs, func(i, j int) bool { return plan.DeleteReleaseIDs[i] < plan.DeleteReleaseIDs[j] })
	sort.Strings(plan.DeleteReleases)
	for rid, byID := range eval.deleteAssetByID {
		if _, deleted := forcedDeleted[rid]; deleted {
			continue
		}
		for _, a := range byID {
			plan.DeleteAssets[rid] = append(plan.DeleteAssets[rid], a)
		}
	}
	for _, rel := range active {
		plan.KeptReleases = append(plan.KeptReleases, rel.Tag)
	}
	sort.Slice(plan.KeptReleases, func(i, j int) bool { return CompareTagNatural(plan.KeptReleases[i], plan.KeptReleases[j]) < 0 })
	return plan, nil
}

// ---- Gitee 远程读取与执行 ----

func readReleaseIndexFromAssets(ctx context.Context, cfg *ReleaseConfig, assets []giteeAsset) (*ReleaseIndex, error) {
	list := make([]ReleaseAsset, 0, len(assets))
	for _, a := range assets {
		list = append(list, ReleaseAsset{Name: a.Name, Size: a.Size, URL: a.BrowserDownloadURL})
	}
	rel := &UpdateRelease{Assets: list}
	if err := loadReleaseIndex(ctx, cfg, rel, nil); err != nil {
		return nil, err
	}
	return rel.Index, nil
}

func loadCleanupReleases(ctx context.Context, cfg *ReleaseConfig, all []giteeReleaseLite) []cleanupRelease {
	out := make([]cleanupRelease, 0, len(all))
	for _, r := range all {
		chID, _ := channelForTag(cfg.Channels, r.Tag)
		cr := cleanupRelease{ID: r.ID, Tag: r.Tag, ChannelID: chID, Assets: r.Assets}
		if chID != "" {
			idx, err := readReleaseIndexFromAssets(ctx, cfg, r.Assets)
			if err == nil && idx != nil && idx.Schema == updateSchema && (idx.Channel == "" || idx.Channel == chID) {
				cr.Index = idx
				cr.Compatible = true
			}
		}
		out = append(out, cr)
	}
	return out
}

func deleteGiteeRelease(ctx context.Context, cfg *ReleaseConfig, releaseID int64) error {
	endpoint := withTokenParam(fmt.Sprintf("%s/releases/%d", apiBase(cfg), releaseID), cfg.token())
	if _, err := giteeRequest(ctx, cfg, http.MethodDelete, endpoint, nil, ""); err != nil {
		return fmt.Errorf("删除旧发布 %d 失败: %w", releaseID, err)
	}
	return nil
}

func deleteGiteeAsset(ctx context.Context, cfg *ReleaseConfig, releaseID, assetID int64, name string) error {
	endpoint := withTokenParam(fmt.Sprintf("%s/releases/%d/attach_files/%d", apiBase(cfg), releaseID, assetID), cfg.token())
	if _, err := giteeRequest(ctx, cfg, http.MethodDelete, endpoint, nil, ""); err != nil {
		return fmt.Errorf("删除旧附件 %s 失败: %w", name, err)
	}
	return nil
}

func rewriteReleaseIndex(ctx context.Context, cfg *ReleaseConfig, releaseID int64, idx *ReleaseIndex) error {
	tmp, err := os.CreateTemp("", "lunar-release-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := writeJSONAtomic(name, idx); err != nil {
		return err
	}
	return uploadAttachFile(ctx, cfg, releaseID, filepath.Clean(name), "release.json", nil)
}

func executeCleanupPlan(ctx context.Context, cfg *ReleaseConfig, plan *cleanupPlan, report func(Progress)) error {
	if plan == nil {
		return nil
	}
	for _, id := range plan.DeleteReleaseIDs {
		if err := deleteGiteeRelease(ctx, cfg, id); err != nil {
			return err
		}
	}
	for releaseID, assets := range plan.DeleteAssets {
		for _, a := range assets {
			if err := deleteGiteeAsset(ctx, cfg, releaseID, a.ID, a.Name); err != nil {
				return err
			}
		}
	}
	for releaseID, idx := range plan.Rewrites {
		idx.Schema = updateSchema
		if idx.Runtime == nil {
			idx.Runtime = defaultRuntimeRef()
		}
		if err := rewriteReleaseIndex(ctx, cfg, releaseID, idx); err != nil {
			return err
		}
	}
	return nil
}
