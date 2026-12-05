package Musician

// dump.go 音乐创作的上下文导出：最近一次创作的需求、形态、蓝图与产物。
//
// 创作按次执行、不保留跨轮对话；导出只覆盖本轮在途状态。

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// agentID 音乐 MV 导演的导出与修复标识。
const agentID = "musician"

// mvRecord 本轮产出的 MV（与 Result 的关键字段一一对应）。
type mvRecord struct {
	// Title 作品标题
	Title string `json:"title"`
	// Mode 创作形态：mv / song / instrumental
	Mode string `json:"mode"`
	// Description 推送卡片上的一行描述
	Description string `json:"description,omitempty"`
	// Duration 整曲时长（秒）
	Duration float64 `json:"duration"`
	// AudioURL 前端可直接播放的音频地址
	AudioURL string `json:"audio_url,omitempty"`
	// MVURL MV 页面地址
	MVURL string `json:"mv_url,omitempty"`
	// MVPath MV 页面相对路径
	MVPath string `json:"mv_path,omitempty"`
	// ShotCount 分镜数量
	ShotCount int `json:"shot_count"`
	// LyricLines 歌词正文行
	LyricLines []string `json:"lyric_lines,omitempty"`
	// LyricTimeline 带演唱时间轴的歌词行（前端同步显示用）
	LyricTimeline []lyricsync.Line `json:"lyric_timeline,omitempty"`
	// Summary 回传给对话者的作品介绍
	Summary string `json:"summary,omitempty"`
}

// lastRunRecord 最近一次 MV 执行记录。
type lastRunRecord struct {
	// Instruction 本轮创作需求
	Instruction string `json:"instruction"`
	// OK 本轮是否成功
	OK bool `json:"ok"`
	// MV 本轮产出的 MV（失败为空）
	MV *mvRecord `json:"mv,omitempty"`
	// Error 本轮错误（成功为空）
	Error string `json:"error,omitempty"`
	// At 本轮记录时间
	At time.Time `json:"at"`
}

var (
	// lastRunMu 保护最近一次执行记录。
	lastRunMu sync.Mutex
	// lastRun 最近一次执行记录（nil 表示本进程内尚未执行）。
	lastRun *lastRunRecord
)

// exportContext 音乐 MV 导演的上下文快照。
func exportContext(includeImages bool) (any, error) {
	_ = includeImages
	lastRunMu.Lock()
	record := lastRun
	lastRunMu.Unlock()
	out := map[string]any{
		"kind":         "musician-context",
		"generated_at": time.Now().Format(time.RFC3339),
	}
	if record == nil {
		out["note"] = "本次进程内还没有执行过音乐 MV"
		return out, nil
	}
	out["last_run"] = record
	return out, nil
}

// recordRun 记录本轮 MV 结果，供导出与修复读取。
func recordRun(instruction string, result Result, err error) {
	record := &lastRunRecord{
		Instruction: instruction,
		OK:          err == nil,
		At:          time.Now(),
	}
	if err != nil {
		record.Error = err.Error()
	} else {
		record.MV = &mvRecord{
			Title:         result.Title,
			Mode:          result.Mode,
			Description:   result.Description,
			Duration:      result.Duration,
			AudioURL:      result.AudioURL,
			MVURL:         result.MVURL,
			MVPath:        result.MVPath,
			ShotCount:     result.ShotCount,
			LyricLines:    result.Lyrics,
			LyricTimeline: result.LyricTimeline,
			Summary:       result.Summary,
		}
	}
	lastRunMu.Lock()
	lastRun = record
	lastRunMu.Unlock()
}

// resetRun 清空最近一次执行记录。
func resetRun() string {
	lastRunMu.Lock()
	had := lastRun != nil
	lastRun = nil
	lastRunMu.Unlock()
	if had {
		return "已清空" + roleLabel + "的最近一次音乐 MV 记录"
	}
	return roleLabel + "当前没有音乐 MV 记录"
}

func init() {
	agentdump.Register(agentdump.Provider{
		ID:          agentID,
		Label:       roleLabel,
		Group:       "Go 智能体",
		Description: roleLabel + "最近一次音乐创作的需求、形态、歌词、分镜与产物",
		Export:      exportContext,
	})
}
