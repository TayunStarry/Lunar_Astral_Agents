package main

// tts.go：TTS 语音合成运行端点。
//
// 复用 Lunar_Harness 的 /broadcaster/synthesize（统一 TTS 引擎槽位：Qwen /
// QwenDesign / OmniVoice），把模型返回的 base64 WAV 作为真实文件写入
// 语音合成结果写入 local_data/multimedia/generated/music，随后由资源库磁盘扫描自动发现。
// 模型方案与能力完全由 models.yaml 推导，不硬编码任何模型 id。

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

func (a *App) handleRunTTS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		TaskID          string   `json:"taskId"`
		ModelID         string   `json:"modelId"`
		Text            string   `json:"text"`
		RefAudioData    string   `json:"refAudioData"`
		RefText         string   `json:"refText"`
		Instruct        string   `json:"instruct"`
		Lang            string   `json:"lang"`
		Seed            *uint64  `json:"seed"`
		Temperature     *float64 `json:"temperature"`
		DisablePostproc *bool    `json:"disablePostproc"`
		Ephemeral       bool     `json:"ephemeral"`
		Name            string   `json:"name"`
		Label           string   `json:"label"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "tts")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeJSONError(w, http.StatusBadRequest, "朗读文本不能为空：请连接文本输入或 AI 作词节点")
		return
	}
	engine := scheme.ParamString("engine", "")
	if engine == "" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("语音模型方案「%s」未在 models.yaml 中声明 engine", scheme.Name))
		return
	}

	payload := map[string]any{
		"text":   text,
		"engine": engine,
	}

	refB64 := rawBase64(body.RefAudioData)
	if refB64 != "" {
		if !scheme.Capability("voiceClone") {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("模型「%s」不支持参考音频声音克隆，请改用支持克隆的语音模型或移除参考音频连接", scheme.Name))
			return
		}
		head, derr := base64.StdEncoding.DecodeString(refB64)
		if derr != nil || len(head) < 12 || string(head[:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
			writeJSONError(w, http.StatusBadRequest, "参考音频仅支持 WAV 音频（RIFF/WAVE）")
			return
		}
		payload["ref_audio_data"] = refB64
		if scheme.Capability("refText") {
			if rt := strings.TrimSpace(body.RefText); rt != "" {
				payload["ref_text"] = rt
			}
		}
	}
	if scheme.Capability("instruct") {
		if instruct := strings.TrimSpace(body.Instruct); instruct != "" {
			payload["instruct"] = instruct
		}
	}
	if scheme.Capability("lang") {
		if lang := strings.TrimSpace(body.Lang); lang != "" {
			payload["lang"] = lang
		}
	}
	if scheme.Capability("seed") && body.Seed != nil {
		payload["seed"] = *body.Seed
	}
	if scheme.Capability("sampling") && body.Temperature != nil && *body.Temperature > 0 {
		payload["temperature"] = *body.Temperature
	}
	if scheme.Capability("postproc") && body.DisablePostproc != nil {
		payload["disable_postproc"] = *body.DisablePostproc
	}

	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("tts")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "语音合成"
	}

	a.Jobs.Begin(taskID, label)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	a.StartTTSPoller(ctx, taskID, engine)
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, err := a.Upstream.PostJSON(ctx, scheme.Endpoint, payload)
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		a.failJob(w, taskID, status, extractAPIError(respBody, fmt.Sprintf("语音合成失败（HTTP %d）", status)))
		return
	}
	var data struct {
		Success     bool    `json:"success"`
		Audio       string  `json:"audio"`
		Voice       string  `json:"voice"`
		SampleRate  int     `json:"sample_rate"`
		Engine      string  `json:"engine"`
		ElapsedMS   int64   `json:"elapsed_ms"`
		Cached      bool    `json:"cached"`
		Error       string  `json:"error"`
		DurationSec float64 `json:"duration_seconds"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, "解析语音合成结果失败")
		return
	}
	if strings.TrimSpace(data.Audio) == "" {
		msg := strings.TrimSpace(data.Error)
		if msg == "" {
			msg = "语音合成完成，但模型接口没有返回音频数据"
		}
		a.failJob(w, taskID, http.StatusBadGateway, msg)
		return
	}
	wavBytes, err := base64.StdEncoding.DecodeString(rawBase64(data.Audio))
	if err != nil || len(wavBytes) < 12 || string(wavBytes[:4]) != "RIFF" || string(wavBytes[8:12]) != "WAVE" {
		a.failJob(w, taskID, http.StatusBadGateway, "语音合成返回的音频不是有效的 WAV 数据")
		return
	}
	duration, sampleRate, ok := wavInfo(wavBytes)
	if !ok && data.DurationSec > 0 {
		duration = data.DurationSec
	}
	if sampleRate == 0 {
		sampleRate = data.SampleRate
	}
	requestedName := strings.TrimSpace(body.Name)
	if requestedName == "" {
		requestedName = "语音-" + time.Now().Format("20060102-150405")
	}
	usedEngine := strings.TrimSpace(data.Engine)
	if usedEngine == "" {
		usedEngine = engine
	}

	var audioPayload map[string]any
	if body.Ephemeral {
		// 演出配音逐句合成时使用临时音频：不写入资源库 generated/，
		// 由下游「演出视频合成」节点统一收进作品文件夹的 audio/lines/ 下。
		wavName := requestedName
		if !strings.EqualFold(filepath.Ext(wavName), ".wav") {
			wavName += ".wav"
		}
		audioPayload = map[string]any{
			"dataUrl":    "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wavBytes),
			"name":       wavName,
			"duration":   duration,
			"sampleRate": sampleRate,
			"voice":      data.Voice,
			"engine":     usedEngine,
			"cached":     data.Cached,
			"size":       len(wavBytes),
			"kind":       "audio",
			"ephemeral":  true,
		}
		a.Jobs.Update(taskID, "整理逐句语音结果…", 99, "local")
	} else {
		rel, audioName, baseName, saveErr := a.saveGeneratedWAV(requestedName, wavBytes)
		if saveErr != nil {
			a.failJob(w, taskID, http.StatusInternalServerError, "写入语音文件失败："+saveErr.Error())
			return
		}
		audioPayload = map[string]any{
			"url":        "/api/library/file/" + escapeLibraryPath(rel),
			"path":       rel,
			"name":       audioName,
			"baseName":   baseName,
			"duration":   duration,
			"sampleRate": sampleRate,
			"voice":      data.Voice,
			"engine":     usedEngine,
			"cached":     data.Cached,
			"size":       len(wavBytes),
			"kind":       "audio",
		}
		a.Jobs.Update(taskID, "写入资源库并整理结果…", 99, "local")
	}
	a.Jobs.Finish(taskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"audio": audioPayload,
		"meta": map[string]any{
			"modelId":   scheme.ID,
			"modelName": scheme.Name,
			"endpoint":  scheme.Endpoint,
			"engine":    usedEngine,
			"elapsedMs": time.Since(started).Milliseconds(),
			"taskId":    taskID,
			"bytes":     len(wavBytes),
		},
	})
}

// StartTTSPoller 在语音合成期间持续更新队列阶段：
// 宿主 broadcaster 槽位处于 loading/synthesizing 时展示真实状态，同时按耗时平滑推进百分比。
func (a *App) StartTTSPoller(ctx context.Context, taskID, engine string) {
	go func() {
		ticker := time.NewTicker(240 * time.Millisecond)
		defer ticker.Stop()
		start := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				elapsed := now.Sub(start).Seconds()
				pct := 8 + int(82*(1-math.Exp(-elapsed/18.0)))
				if pct > 92 {
					pct = 92
				}
				stage := "正在准备语音合成…"
				if slot := a.Upstream.BroadcasterSlot(ctx); slot != nil {
					state := strings.ToLower(stringField(slot, "state"))
					current := stringField(slot, "engine")
					switch {
					case state == "loading" || state == "unloading":
						stage = "正在切换语音模型…"
					case state == "synthesizing" && strings.EqualFold(current, engine):
						stage = "正在合成语音…"
					case state == "ready" && strings.EqualFold(current, engine):
						stage = "正在合成语音…"
					default:
						stage = "正在合成语音…"
					}
				} else {
					stage = "正在加载语音模型并合成…"
				}
				a.Jobs.Update(taskID, stage, pct, "local")
			}
		}
	}()
}

// wavInfo 从 RIFF/WAVE 头计算时长与采样率，避免额外依赖音频探测工具。
func wavInfo(data []byte) (duration float64, sampleRate int, ok bool) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0, 0, false
	}
	pos := 12
	byteRate := 0
	dataSize := 0
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		pos += 8
		if id == "fmt " && size >= 12 && pos+12 <= len(data) {
			sampleRate = int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
			byteRate = int(binary.LittleEndian.Uint32(data[pos+8 : pos+12]))
		}
		if id == "data" {
			dataSize = size
			if dataSize <= 0 || pos+dataSize > len(data) {
				dataSize = len(data) - pos
			}
			break
		}
		if size < 0 {
			break
		}
		pos += size + (size & 1)
	}
	if byteRate > 0 && dataSize > 0 {
		duration = float64(dataSize) / float64(byteRate)
		ok = true
	}
	return duration, sampleRate, ok
}

// saveGeneratedWAV 将合成结果写入 local_data/multimedia/generated/music 并返回资源库引用。
func (a *App) saveGeneratedWAV(rawName string, data []byte) (rel, fileName, baseName string, err error) {
	dir := filepath.Join(a.DataRoot, "multimedia", "generated", "music")
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return "", "", "", err
	}
	base := sanitizeGeneratedName(rawName)
	if base == "" {
		base = "语音-" + time.Now().Format("20060102-150405")
	}
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if base == "" {
		base = "语音-" + time.Now().Format("20060102-150405")
	}
	candidate := base
	for i := 2; i < 1000; i++ {
		target := filepath.Join(dir, candidate+".wav")
		if _, statErr := os.Stat(target); os.IsNotExist(statErr) {
			baseName = candidate
			fileName = candidate + ".wav"
			rel = "multimedia/generated/music/" + fileName
			if err = os.WriteFile(target, data, 0o644); err != nil {
				return "", "", "", err
			}
			return rel, fileName, baseName, nil
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return "", "", "", fmt.Errorf("无法分配唯一的语音文件名")
}

func sanitizeGeneratedName(raw string) string {
	text := strings.TrimSpace(raw)
	text = strings.TrimSuffix(text, ".wav")
	text = strings.TrimSuffix(text, ".WAV")
	var b strings.Builder
	count := 0
	for _, r := range text {
		if count >= 60 {
			break
		}
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('-')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
		count++
	}
	return strings.Trim(b.String(), " .-")
}
