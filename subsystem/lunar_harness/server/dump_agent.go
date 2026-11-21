package server

// dump_agent.go 单个智能体的完整上下文导出（Markdown）。
//
// 数据来源是 protocol/agentbase 在每次模型调用时留存的快照：
// 请求 messages → 回复（思考/正文/工具调用）→ 工具结果。
// 这里只补一件事——把内联的图片/音频落盘成可访问 URL，然后交给 agentdump 排版；
// 不在服务端重新拼模型请求，也不从链里取私有上下文结构。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	persistence "LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// dumpAgentContext 导出单个智能体的全部上下文为 Markdown。
func dumpAgentContext(agent string) (DataDumpResponse, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return DataDumpResponse{OK: false, Error: "缺少智能体标识"}, nil
	}

	content, calls, err := agentdump.ExportAgentContextMD(agent, dumpMediaResolver)
	if err != nil {
		return DataDumpResponse{OK: false, Target: agent, Error: err.Error()}, nil
	}
	if strings.TrimSpace(content) == "" {
		return DataDumpResponse{OK: false, Target: agent, Error: "导出内容为空"}, nil
	}

	path, size, err := writeDumpFile("agent-"+agent, "md", []byte(content))
	if err != nil {
		return DataDumpResponse{OK: false, Target: agent, Error: err.Error()}, err
	}
	logger.Info("LunarHarness", "智能体上下文已导出: %s（%s，%d 次调用 / %d 字节）", path, agent, calls, size)
	return DataDumpResponse{
		OK: true, Path: path, Bytes: size, Records: calls,
		Filename: filepath.Base(path), Target: agent,
	}, nil
}

// dumpMediaResolver 把内联媒体写入 local_data/logs/dump/media/，返回本机可访问 URL。
// 按内容哈希命名，同一张图在多个上下文里只落一份；写盘失败时返回空串，由排版侧降级为文字说明。
func dumpMediaResolver(mime string, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	digest := sha256.Sum256(data)
	name := hex.EncodeToString(digest[:16]) + mediaExtension(mime, data)
	rel := filepath.ToSlash(filepath.Join("logs", "dump", "media", name))
	if _, err := persistence.SaveFileEx(rel, persistence.SaveOptions{Overwrite: true}, bytes.NewReader(data)); err != nil {
		logger.Warn("LunarHarness", "导出媒体失败: %v", err)
		return ""
	}
	return config.LocalBaseURL() + "/file/read/" + rel
}

// mediaExtension 依据 MIME 推断扩展名，未知类型再做一次内容嗅探。
func mediaExtension(mime string, data []byte) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/ogg":
		return ".ogg"
	case "audio/webm":
		return ".webm"
	case "audio/flac":
		return ".flac"
	}
	switch http.DetectContentType(data) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "audio/wave", "audio/wav":
		return ".wav"
	}
	return ".bin"
}
