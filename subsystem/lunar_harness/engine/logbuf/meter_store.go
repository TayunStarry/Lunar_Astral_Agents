package logbuf

// meter_store.go 模型调用计量的持久化。
//
// 计量数据原本只存在于进程内，重启即归零。这里把它落到
// <LocalDir>/database/json/model_stats.json：
//   - 启动时 LoadModelStats 读回上次累计值，界面接着往上累加；
//   - 每次入账后按 meterSaveInterval 节流写盘，意外关闭最多丢一个间隔；
//   - 正常退出由 GracefulShutdown 调用 SaveModelStats 立即写盘。
//
// 写入采用「临时文件 + 改名」的原子替换，避免写到一半被中断留下半截 JSON。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/database"
)

// LoadModelStats 读取上次累计的计量数据；文件不存在按首次启动处理。
func LoadModelStats() error {
	data, err := os.ReadFile(meterFilePath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var stored ModelCallStats
	if err := json.Unmarshal(data, &stored); err != nil {
		// 文件损坏（如被中断留下空字节）：丢弃损坏文件按首次启动处理，
		// 下一次落盘即恢复为正常文件，不让每次启动都重复报错。
		_ = os.Remove(meterFilePath())
		return nil
	}
	meterMu.Lock()
	meterStats = stored
	meterDirty = false
	meterLastSave = time.Now()
	meterMu.Unlock()
	return nil
}

// cloneModelStats 复制计量数据，连同两张按智能体拆分的 map 一起复制。
//
// 读快照与落盘都可能在入账之后继续执行；只复制结构体会共享 map，
// 与并发写入相撞时既可能读到半更新状态，也可能直接触发并发 map 读写。
func cloneModelStats(stats ModelCallStats) ModelCallStats {
	out := stats
	if stats.AgentCalls != nil {
		out.AgentCalls = make(map[string]int64, len(stats.AgentCalls))
		for agent, calls := range stats.AgentCalls {
			out.AgentCalls[agent] = calls
		}
	}
	if stats.AgentUsage != nil {
		out.AgentUsage = make(map[string]AgentUsage, len(stats.AgentUsage))
		for agent, usage := range stats.AgentUsage {
			out.AgentUsage[agent] = usage
		}
	}
	if stats.ModelUsage != nil {
		out.ModelUsage = make(map[string]ModelUsage, len(stats.ModelUsage))
		for model, usage := range stats.ModelUsage {
			out.ModelUsage[model] = usage
		}
	}
	return out
}

// SaveModelStats 立即落盘；没有新数据时不重复写。
func SaveModelStats() error {
	meterMu.Lock()
	if !meterDirty {
		meterMu.Unlock()
		return nil
	}
	snapshot := cloneModelStats(meterStats)
	meterDirty = false
	meterLastSave = time.Now()
	meterMu.Unlock()

	if err := writeMeterFile(snapshot); err != nil {
		// 写失败保留脏标记，下一次入账或退出时重试，不让累计值悄悄丢掉。
		meterMu.Lock()
		meterDirty = true
		meterMu.Unlock()
		return err
	}
	return nil
}

// scheduleMeterSave 入账后按间隔触发后台落盘；已有任务或未到间隔时直接返回。
func scheduleMeterSave() {
	meterMu.Lock()
	if meterSaving || !meterDirty || time.Since(meterLastSave) < meterSaveInterval {
		meterMu.Unlock()
		return
	}
	meterSaving = true
	meterMu.Unlock()

	go func() {
		defer func() {
			meterMu.Lock()
			meterSaving = false
			meterMu.Unlock()
		}()
		// 自动落盘失败不阻塞推理：脏标记已由 SaveModelStats 恢复，后续会重试。
		_ = SaveModelStats()
	}()
}

// meterFilePath 计量文件路径（LocalDir 变化时自动跟随）。
func meterFilePath() string {
	return database.PathFor(filepath.Clean(config.LocalDir), meterFileName)
}

// writeMeterFile 原子写入：先写同目录临时文件，再改名覆盖目标。
func writeMeterFile(stats ModelCallStats) error {
	path := meterFilePath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(stats, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, "model_stats-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	// 先刷盘再改名：避免异常中断后留下零填充的残缺文件。
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}
