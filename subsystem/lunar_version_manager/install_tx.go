package main

// ==== 事务安装：计划 → 备份 → 覆盖 → 状态 → 提交 / 回滚 / 启动恢复 ====
//
// 事务语义：安装前落盘 journal，任何写入失败都确定性回滚；
// 进程在任意点中断，下次启动由 RecoverOnStart 回滚到安装前状态。

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ApplyPlan 执行一次原子安装；调用方需保证持有单实例锁。
func ApplyPlan(plan InstallPlan, report func(Progress)) (err error) {
	if report == nil {
		report = func(Progress) {}
	}
	if err := validatePlan(plan); err != nil {
		return err
	}

	j, err := buildJournal(plan)
	if err != nil {
		return fmt.Errorf("生成事务计划失败: %w", err)
	}
	if err := saveJournal(j.Target, j); err != nil {
		return fmt.Errorf("写入事务日志失败: %w", err)
	}
	report(Progress{Phase: phasePrepared, Total: len(j.Files), Message: "事务计划已落盘"})

	if err := setJournalPhase(j.Target, j, phaseBackup); err != nil {
		return fmt.Errorf("写入备份阶段失败: %w", err)
	}
	for i, f := range j.Files {
		if !f.HadOld {
			continue
		}
		if err := backupOne(j, f); err != nil {
			return failAndRollback(j, fmt.Errorf("备份 %s 失败: %w", f.Path, err), report)
		}
		report(Progress{Phase: phaseBackup, Done: i + 1, Total: len(j.Files), Percent: percent(i+1, len(j.Files)), Message: f.Path})
	}

	if err := setJournalPhase(j.Target, j, phaseApplying); err != nil {
		return failAndRollback(j, fmt.Errorf("写入覆盖阶段失败: %w", err), report)
	}
	for i, f := range j.Files {
		if err := applyOne(j, f); err != nil {
			return failAndRollback(j, fmt.Errorf("覆盖 %s 失败: %w", f.Path, err), report)
		}
		report(Progress{Phase: phaseApplying, Done: i + 1, Total: len(j.Files), Percent: percent(i+1, len(j.Files)), Message: f.Path})
	}

	if err := writeState(j.Target, j.StateAfter); err != nil {
		return failAndRollback(j, fmt.Errorf("写入安装状态失败: %w", err), report)
	}
	if err := writeVersionBeacon(j.Target, j.BeaconAfter); err != nil {
		return failAndRollback(j, fmt.Errorf("同步版本信标失败: %w", err), report)
	}
	if err := setJournalPhase(j.Target, j, phaseCommitted); err != nil {
		return fmt.Errorf("写入提交阶段失败: %w", err)
	}
	finishCommitted(j)
	report(Progress{Phase: phaseCommitted, Done: len(j.Files), Total: len(j.Files), Percent: 100, Message: "安装完成"})
	return nil
}

func validatePlan(plan InstallPlan) error {
	if strings.TrimSpace(plan.Target) == "" {
		return fmt.Errorf("安装计划缺少目标目录")
	}
	if strings.TrimSpace(plan.Staging) == "" {
		return fmt.Errorf("安装计划缺少解压目录")
	}
	if len(plan.Files) == 0 {
		return fmt.Errorf("安装计划没有文件")
	}
	target, err := filepath.Abs(plan.Target)
	if err != nil {
		return err
	}
	for _, f := range plan.Files {
		if _, err := safeJoin(target, f.Path); err != nil {
			return err
		}
		staged, err := safeJoin(plan.Staging, f.Path)
		if err != nil {
			return err
		}
		if _, err := os.Stat(staged); err != nil {
			return fmt.Errorf("解压文件缺失: %s: %w", f.Path, err)
		}
	}
	return nil
}

func backupOne(j *Journal, f FileEntry) error {
	dest, err := safeJoin(j.Target, f.Path)
	if err != nil {
		return err
	}
	backup, err := safeJoin(j.Backup, f.Path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
		return err
	}
	return moveWithRetry(dest, backup)
}

func applyOne(j *Journal, f FileEntry) error {
	staged, err := safeJoin(j.Staging, f.Path)
	if err != nil {
		return err
	}
	dest, err := safeJoin(j.Target, f.Path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	return moveWithRetry(staged, dest)
}

func failAndRollback(j *Journal, cause error, report func(Progress)) error {
	rollbackErr := RollbackJournal(j, report)
	if rollbackErr != nil {
		return fmt.Errorf("%w；回滚失败: %v", cause, rollbackErr)
	}
	return fmt.Errorf("%w；已回滚到安装前状态", cause)
}

func finishCommitted(j *Journal) {
	if withinRoot(stagingRoot(j.Target), j.Staging) {
		if err := os.RemoveAll(j.Staging); err != nil {
			logf("清理解压目录失败（可忽略）: %v", err)
		}
	}
	pruneUpdateBackups(j.Target, backupKeep)
	if err := os.Remove(journalPath(j.Target)); err != nil && !os.IsNotExist(err) {
		logf("移除事务日志失败（可忽略）: %v", err)
	}
}

func pruneUpdateBackups(target string, keep int) {
	if keep <= 0 {
		return
	}
	root := backupRoot(target)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	for _, name := range names[:len(names)-keep] {
		dir := filepath.Join(root, name)
		if err := os.RemoveAll(dir); err != nil {
			logf("剪枝备份失败: %s: %v", dir, err)
		}
	}
}

// loadJournal 读取事务日志；不存在时返回 nil, nil。
func loadJournal(target string) (*Journal, error) {
	var j Journal
	if err := readJSONFile(journalPath(target), &j); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if j.Schema != updateSchema {
		return nil, fmt.Errorf("不支持的事务日志版本: %d", j.Schema)
	}
	return &j, nil
}

func saveJournal(target string, j *Journal) error {
	return writeJSONAtomic(journalPath(target), j)
}

func setJournalPhase(target string, j *Journal, phase string) error {
	j.Phase = phase
	return saveJournal(target, j)
}

// buildJournal 依据安装计划生成事务日志（含缺失目录与安装前后状态）。
func buildJournal(plan InstallPlan) (*Journal, error) {
	absTarget, err := filepath.Abs(plan.Target)
	if err != nil {
		return nil, err
	}
	absStaging, err := filepath.Abs(plan.Staging)
	if err != nil {
		return nil, err
	}
	nonce := newNonce()
	backup := plan.Backup
	if backup == "" {
		backup = filepath.Join(backupRoot(absTarget), nonce)
	}
	created, err := missingDirsForTargets(absTarget, plan.Files)
	if err != nil {
		return nil, err
	}
	files := make([]FileEntry, 0, len(plan.Files))
	var total int64
	for _, f := range plan.Files {
		dest, err := safeJoin(absTarget, f.Path)
		if err != nil {
			return nil, err
		}
		info, statErr := os.Stat(dest)
		hadOld := statErr == nil && !info.IsDir()
		if statErr != nil && !os.IsNotExist(statErr) {
			return nil, statErr
		}
		entry := f
		entry.HadOld = hadOld
		files = append(files, entry)
		total += f.Size
	}
	stateBefore, err := readState(absTarget)
	if err != nil {
		return nil, err
	}
	appVersion := plan.AppVersion
	if appVersion == "" {
		if stateBefore != nil && stateBefore.Version != "" {
			appVersion = stateBefore.Version
		} else {
			appVersion = plan.FromVersion
		}
	}
	components := map[string]string{}
	if stateBefore != nil {
		for k, v := range stateBefore.Components {
			components[k] = v
		}
	}
	for _, f := range files {
		group := f.Group
		if group == "" {
			continue
		}
		components[group] = plan.ToVersion
	}
	if plan.Component != "" {
		components[plan.Component] = plan.ToVersion
	}
	stateAfter := &State{
		Schema:      updateSchema,
		Version:     appVersion,
		InstalledAt: time.Now().Format(time.RFC3339),
		SourceTag:   plan.ToVersion,
		FileCount:   len(files),
		Bytes:       total,
		LastResult:  "success",
		LastPackage: &PackageRef{Kind: plan.Kind, Version: plan.ToVersion, BaseVersion: plan.BaseVersion},
		Components:  components,
	}
	now := time.Now()
	beaconBefore := readVersionBeaconFull(absTarget)
	return &Journal{
		Schema:       updateSchema,
		Nonce:        nonce,
		Phase:        phasePrepared,
		Target:       absTarget,
		FromVersion:  plan.FromVersion,
		ToVersion:    plan.ToVersion,
		Staging:      absStaging,
		Backup:       backup,
		CreatedDirs:  created,
		Files:        files,
		StateBefore:  stateBefore,
		StateAfter:   stateAfter,
		BeaconBefore: beaconBefore,
		BeaconAfter:  &VersionBeacon{Version: appVersion, WriteAt: now.Format(time.RFC3339)},
	}, nil
}

func missingDirsForTargets(target string, files []FileEntry) ([]string, error) {
	seen := make(map[string]bool)
	var out []string
	for _, f := range files {
		dest, err := safeJoin(target, f.Path)
		if err != nil {
			return nil, err
		}
		missing, err := collectMissingDirs(filepath.Dir(dest))
		if err != nil {
			return nil, err
		}
		for _, dir := range missing {
			if seen[dir] {
				continue
			}
			seen[dir] = true
			out = append(out, dir)
		}
	}
	return out, nil
}

func collectMissingDirs(dir string) ([]string, error) {
	var reversed []string
	cur := dir
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("路径不是目录: %s", cur)
			}
			break
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		reversed = append(reversed, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	out := make([]string, 0, len(reversed))
	for i := len(reversed) - 1; i >= 0; i-- {
		out = append(out, reversed[i])
	}
	return out, nil
}

// RollbackJournal 按事务日志做确定性回滚（幂等，可在任意中断点重复执行）。
func RollbackJournal(j *Journal, report func(Progress)) error {
	if report == nil {
		report = func(Progress) {}
	}
	if j == nil {
		return fmt.Errorf("缺少事务日志")
	}
	if j.Phase == phaseCommitted {
		return fmt.Errorf("事务已提交，不能回滚")
	}
	_ = setJournalPhase(j.Target, j, phaseRollingBack)

	trash := filepath.Join(trashRoot(j.Target), j.Nonce)
	total := len(j.Files)
	for i, f := range j.Files {
		if err := rollbackOne(j, f, trash); err != nil {
			return fmt.Errorf("回滚 %s 失败: %w", f.Path, err)
		}
		report(Progress{Phase: phaseRollingBack, Done: i + 1, Total: total, Percent: percent(i+1, total), Message: f.Path})
	}
	for i := len(j.CreatedDirs) - 1; i >= 0; i-- {
		_ = os.Remove(j.CreatedDirs[i])
	}
	if j.StateBefore != nil {
		if err := writeState(j.Target, j.StateBefore); err != nil {
			return fmt.Errorf("恢复安装状态失败: %w", err)
		}
	} else {
		if err := os.Remove(statePath(j.Target)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清除安装状态失败: %w", err)
		}
	}
	if j.BeaconBefore != nil {
		if err := writeVersionBeacon(j.Target, j.BeaconBefore); err != nil {
			return fmt.Errorf("恢复版本信标失败: %w", err)
		}
	} else {
		_ = os.Remove(versionBeaconPath(j.Target))
	}
	if withinRoot(stagingRoot(j.Target), j.Staging) {
		_ = os.RemoveAll(j.Staging)
	}
	_ = os.RemoveAll(trash)
	if withinRoot(backupRoot(j.Target), j.Backup) {
		_ = os.RemoveAll(j.Backup)
	}
	_ = setJournalPhase(j.Target, j, phaseRolledBack)
	_ = os.Remove(journalPath(j.Target))
	report(Progress{Phase: phaseRolledBack, Done: total, Total: total, Percent: 100, Message: "已回滚到安装前状态"})
	return nil
}

func rollbackOne(j *Journal, f FileEntry, trash string) error {
	dest, err := safeJoin(j.Target, f.Path)
	if err != nil {
		return err
	}
	backup, err := safeJoin(j.Backup, f.Path)
	if err != nil {
		return err
	}
	if f.HadOld {
		if !fileExists(backup) {
			return nil
		}
		if fileExists(dest) {
			if err := moveToTrash(trash, dest, f.Path); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return moveWithRetry(backup, dest)
	}
	if fileExists(dest) {
		return moveToTrash(trash, dest, f.Path)
	}
	return nil
}

func moveToTrash(trash, src, rel string) error {
	dst, err := safeJoin(trash, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return moveWithRetry(src, dst)
}

// RecoverOnStart 启动时恢复上次中断的事务并清理残留。
func RecoverOnStart(target string) (bool, error) {
	j, err := loadJournal(target)
	if err != nil {
		return false, err
	}
	if j == nil {
		cleanupStaleWork(target)
		return false, nil
	}
	switch j.Phase {
	case phaseCommitted:
		if withinRoot(stagingRoot(target), j.Staging) {
			_ = os.RemoveAll(j.Staging)
		}
		pruneUpdateBackups(target, backupKeep)
		_ = os.Remove(journalPath(target))
		cleanupStaleWork(target)
		logf("上次安装已提交，已补做清理")
		return false, nil
	case phaseRolledBack:
		_ = os.RemoveAll(filepath.Join(trashRoot(target), j.Nonce))
		_ = os.Remove(journalPath(target))
		cleanupStaleWork(target)
		return true, nil
	default:
		logf("检测到未完成事务（%s），开始回滚到 %s", j.Phase, j.FromVersion)
		if err := RollbackJournal(j, nil); err != nil {
			return true, fmt.Errorf("启动恢复回滚失败: %w", err)
		}
		cleanupStaleWork(target)
		return true, nil
	}
}

func cleanupStaleWork(target string) {
	cutoff := time.Now().Add(-staleWorkAge)
	for _, root := range []string{stagingRoot(target), downloadRoot(target)} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || info.ModTime().After(cutoff) {
				continue
			}
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
	entries, err := os.ReadDir(trashRoot(target))
	if err != nil {
		return
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(trashRoot(target), e.Name()))
	}
}

// errNotExist 包装 os.ErrNotExist 便于 errors.Is 判断。
func isNotExist(err error) bool { return errors.Is(err, os.ErrNotExist) }
