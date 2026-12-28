package debugsnap

// snapshot.go 告警调试快照。
//
// 告警（WARN / ERROR / FATAL）全局始终触发调试快照：把「原始日志」「推理实况」
// 「全部智能体上下文」持久化到 local_data/logs/debug/<30 分钟窗口>-<签名>.zip，
// 且**不打开**月华/琉璃任何前端窗口。
//
// 合并去重：同一 30 分钟时间窗口内重复/相似的告警（模块、子模块一致，消息里的
// 数字归一化后一致）合并进同一份 zip 归档文件，只记录一条 occurrences 而不重新
// 取数落盘，避免高频刷新产生大量重复快照干扰问题排查。
//
// 分层：logger 负责把警告及以上事件回调钩子（engine/logger），本包负责去重限流 +
// 取数 + 归档落盘，app 层在装配时把两者接上。本包刻意不 import app / server / browser：
// 快照链路里没有任何窗口打开逻辑。

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// namedFile 归档内的一个条目。
type namedFile struct {
	name string
	body string
}

// HandleAlert 告警钩子实现（由 app 装配为 logger.SetAlertHook）。
//
// 非阻塞是硬约束：本函数运行在每一次告警的日志调用路径上，只做
// 「级别判定 → 原子抢占 → 归档路径判定 → 启动后台 goroutine」，
// 取数与写盘全部在 goroutine 内完成。并发告警由 snapshotBusy 合并为一次快照。
func HandleAlert(level, module, sub, msg string) {
	switch level {
	case "WARN", "ERROR", "FATAL":
	default:
		return
	}
	if !snapshotBusy.CompareAndSwap(false, true) {
		return
	}

	alert := Alert{
		Level:   level,
		Module:  module,
		Sub:     sub,
		Message: msg,
		At:      nowFunc(),
	}
	path := archivePath(alert.At, alertSignature(module, sub, msg))

	// 同窗口同签名的归档已存在：直接合并告警记录，不重新取数、不受冷却限制。
	if _, err := os.Stat(path); err == nil {
		snapshotWG.Add(1)
		go func() {
			defer snapshotWG.Done()
			defer snapshotBusy.Store(false)
			if err := mergeArchive(path, alert); err != nil {
				// 合并失败只记一条日志；此时 snapshotBusy 尚未释放，不会递归触发快照。
				logger.Error("DebugSnapshot", "调试快照合并失败: %v", err)
			}
		}()
		return
	}

	// 新建归档受冷却限流：冷却期内不同签名的告警直接放弃。
	last := lastSnapshotAt.Load()
	if last != 0 && alert.At.UnixNano()-last < int64(snapshotCooldown) {
		snapshotBusy.Store(false)
		return
	}
	lastSnapshotAt.Store(alert.At.UnixNano())

	snapshotWG.Add(1)
	go func() {
		defer snapshotWG.Done()
		defer snapshotBusy.Store(false)
		saved, err := writeArchive(alert)
		if err != nil {
			// 写失败只记一条日志；此时 snapshotBusy 尚未释放、且限流时间已占位，
			// 不会因这条 Error 再次触发快照。
			logger.Error("DebugSnapshot", "调试快照写入失败: %v", err)
			return
		}
		logger.Info("DebugSnapshot", "调试快照已写入: %s", saved)
	}()
}

// mergeWindowStart 返回时刻所属的 30 分钟窗口起点。
func mergeWindowStart(at time.Time) time.Time {
	return at.Truncate(mergeWindow)
}

// archivePath 计算归档文件路径：<LocalDir>/logs/debug/<窗口起点>-<签名>.zip。
func archivePath(at time.Time, signature string) string {
	root := filepath.Join(config.LocalDir, "logs", "debug")
	return filepath.Join(root, fmt.Sprintf("%s-%s.zip", mergeWindowStart(at).Format("20060102-1504"), signature))
}

// alertSignature 生成告警相似度签名：模块 + 子模块 + 归一化正文。
//
// 正文中的连续数字统一折叠为 #，因此「第 1 次失败」与「第 2 次失败」视为相似告警，
// 在同一 30 分钟窗口内合并到同一归档。
func alertSignature(module, sub, msg string) string {
	sum := sha256.Sum256([]byte(module + "|" + sub + "|" + normalizeAlertMessage(msg)))
	return hex.EncodeToString(sum[:4])
}

// normalizeAlertMessage 归一化告警正文：转小写、折叠空白、连续数字替换为 #。
func normalizeAlertMessage(msg string) string {
	fields := strings.Fields(strings.TrimSpace(msg))
	joined := strings.ToLower(strings.Join(fields, " "))
	var b strings.Builder
	prevDigit := false
	for _, r := range joined {
		if unicode.IsDigit(r) {
			if !prevDigit {
				b.WriteByte('#')
			}
			prevDigit = true
			continue
		}
		prevDigit = false
		b.WriteRune(r)
	}
	return b.String()
}

// newMeta 构造首条告警对应的快照元信息。
func newMeta(alert Alert) Meta {
	start := mergeWindowStart(alert.At)
	version := strings.TrimSpace(logbuf.BuildVersion())
	if version == "" {
		version = "unknown"
	}
	at := alert.At.Format(time.RFC3339Nano)
	return Meta{
		Kind:            snapshotKind,
		WindowStart:     start.Format(time.RFC3339),
		WindowEnd:       start.Add(mergeWindow).Format(time.RFC3339),
		Signature:       alertSignature(alert.Module, alert.Sub, alert.Message),
		TriggeredAt:     at,
		LastTriggeredAt: at,
		Count:           1,
		Level:           alert.Level,
		Module:          alert.Module,
		Sub:             alert.Sub,
		Message:         alert.Message,
		Version:         version,
		RawLogsSource:   rawLogsSourceNote,
		ReasoningSource: reasoningSourceNote,
		AgentsSource:    agentsSourceNote,
		Files:           []string{rawLogsFile, reasoningFile, agentsFile, metaFile},
		Occurrences: []Occurrence{{
			At: at, Level: alert.Level, Module: alert.Module, Sub: alert.Sub, Message: alert.Message,
		}},
		Note: snapshotNote,
	}
}

// writeArchive 同步写入一份新归档（供后台 goroutine 与单测直接调用）。
// 归档已存在（同窗口同签名的并发/直接调用）时改为合并，避免覆盖既有告警记录。
func writeArchive(alert Alert) (string, error) {
	path := archivePath(alert.At, alertSignature(alert.Module, alert.Sub, alert.Message))
	if _, err := os.Stat(path); err == nil {
		if err := mergeArchive(path, alert); err != nil {
			return "", err
		}
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", fmt.Errorf("创建快照目录失败: %w", err)
	}

	rawLogs := sources.rawLogs()
	reasoning, reasoningErr := sources.reasoning()
	if reasoningErr != nil {
		reasoning = errorJSON(reasoningErr)
	}
	agents, agentsErr := sources.agents()
	if agentsErr != nil {
		agents = errorJSON(agentsErr)
	}
	meta, err := marshalIndent(newMeta(alert))
	if err != nil {
		return "", fmt.Errorf("序列化 meta.json 失败: %w", err)
	}
	files := []namedFile{
		{rawLogsFile, rawLogs},
		{reasoningFile, reasoning},
		{agentsFile, agents},
		{metaFile, meta},
	}
	if err := writeArchiveFile(path, files); err != nil {
		return "", err
	}
	return path, nil
}

// mergeArchive 把一次相似告警合并进既有 zip 归档：只更新 meta.json 的
// occurrences / count / last_triggered_at，不重新取数、不重写其余证据文件。
func mergeArchive(path string, alert Alert) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("打开快照归档失败: %w", err)
	}
	bodies := make(map[string]string)
	var meta Meta
	hasMeta := false
	for _, entry := range zr.File {
		rc, openErr := entry.Open()
		if openErr != nil {
			zr.Close()
			return fmt.Errorf("读取归档条目 %s 失败: %w", entry.Name, openErr)
		}
		body, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			zr.Close()
			return fmt.Errorf("读取归档条目 %s 失败: %w", entry.Name, readErr)
		}
		if entry.Name == metaFile {
			if err := json.Unmarshal(body, &meta); err != nil {
				zr.Close()
				return fmt.Errorf("解析归档 meta.json 失败: %w", err)
			}
			hasMeta = true
			continue
		}
		bodies[entry.Name] = string(body)
	}
	zr.Close()
	if !hasMeta {
		return fmt.Errorf("归档缺少 %s: %s", metaFile, path)
	}

	at := alert.At.Format(time.RFC3339Nano)
	meta.Occurrences = append(meta.Occurrences, Occurrence{
		At: at, Level: alert.Level, Module: alert.Module, Sub: alert.Sub, Message: alert.Message,
	})
	meta.Count = len(meta.Occurrences)
	meta.LastTriggeredAt = at
	metaJSON, err := marshalIndent(meta)
	if err != nil {
		return fmt.Errorf("序列化 meta.json 失败: %w", err)
	}

	files := make([]namedFile, 0, len(bodies)+1)
	for _, name := range []string{rawLogsFile, reasoningFile, agentsFile} {
		if body, ok := bodies[name]; ok {
			files = append(files, namedFile{name, body})
			delete(bodies, name)
		}
	}
	for name, body := range bodies {
		files = append(files, namedFile{name, body})
	}
	files = append(files, namedFile{metaFile, metaJSON})
	return writeArchiveFile(path, files)
}

// writeArchiveFile 以「临时文件 + 原子替换」写入 zip 归档。
func writeArchiveFile(path string, files []namedFile) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("创建快照归档失败: %w", err)
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	zw := zip.NewWriter(f)
	for _, file := range files {
		w, createErr := zw.Create(file.name)
		if createErr != nil {
			_ = zw.Close()
			cleanup()
			return fmt.Errorf("写入归档条目 %s 失败: %w", file.name, createErr)
		}
		if _, writeErr := io.WriteString(w, file.body); writeErr != nil {
			_ = zw.Close()
			cleanup()
			return fmt.Errorf("写入归档条目 %s 失败: %w", file.name, writeErr)
		}
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return fmt.Errorf("封装快照归档失败: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("封存快照归档失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows 覆盖既有文件失败时退回「删除旧归档 + 改名」，归档内容已是最新。
		if removeErr := os.Remove(path); removeErr == nil || os.IsNotExist(removeErr) {
			if retryErr := os.Rename(tmp, path); retryErr == nil {
				return nil
			} else {
				err = retryErr
			}
		}
		_ = os.Remove(tmp)
		return fmt.Errorf("落盘快照归档失败: %w", err)
	}
	return nil
}

// collectRawLogs 复用「原始日志」缓冲，按 JSON Lines 写出。
func collectRawLogs() string {
	content, _ := logbuf.BuildRawLogsJSONL()
	return content
}

// collectReasoning 复用核心智能实况的导出（轮次环形缓冲）。
func collectReasoning() (string, error) {
	return logbuf.BuildTranscriptJSON()
}

// collectAgentsContext 导出全部已注册智能体的上下文并合并为一个 JSON 文件。
//
// 单个目标导出失败只记入该条目的 error 字段，不影响其余目标——
// 告警时刻正需要「能拿到多少写多少」，不能让一个坏 provider 毁掉整份快照。
func collectAgentsContext() (string, error) {
	providers := agentdump.List()
	entries := make([]AgentEntry, 0, len(providers))
	for _, provider := range providers {
		entry := AgentEntry{ID: provider.ID, Label: provider.Label, Group: provider.Group}
		content, err := agentdump.Export(provider.ID, false)
		switch {
		case err != nil:
			entry.Error = err.Error()
		case strings.TrimSpace(content) == "":
			entry.Error = "导出内容为空"
		case json.Valid([]byte(content)):
			entry.Content = json.RawMessage(content)
		default:
			// 非 JSON 内容按字符串保存，保证文件仍是合法 JSON
			quoted, quoteErr := json.Marshal(content)
			if quoteErr != nil {
				entry.Error = quoteErr.Error()
			} else {
				entry.Content = quoted
			}
		}
		entries = append(entries, entry)
	}
	return marshalIndent(AgentsContext{
		Kind:        "lunar-agents-context",
		GeneratedAt: time.Now().Format(time.RFC3339),
		Source:      agentsSourceNote,
		Count:       len(entries),
		Agents:      entries,
	})
}

// marshalIndent 缩进序列化（关闭 HTML 转义，便于人工阅读）
func marshalIndent(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// errorJSON 把取数错误写成合法 JSON（该文件仍会落盘，便于看出缺数据的原因）
func errorJSON(err error) string {
	content, marshalErr := marshalIndent(map[string]string{"error": err.Error()})
	if marshalErr != nil {
		return "{\"error\":\"取数失败\"}\n"
	}
	return content
}