package lyricsync

// type.go 歌词对齐对外类型。
//
// 强制对齐模型按「词」输出时间戳；本流程把歌词逐字（汉字之间加空格）送入，
// 因此一个词就是一个字。装配层注入的钩子在原生层完成推理，
// 歌词时间轴模块只负责组织文本、调用与按行聚合。

import "context"

// Word 强制对齐返回的一个词。
type Word struct {
	// Text 词文本（逐字送入时为单个汉字）
	Text string
	// Start 起始秒
	Start float64
	// End 结束秒
	End float64
}

// AlignRequest 一次强制对齐请求。
type AlignRequest struct {
	// TrackPath 整曲 WAV 路径；Samples 为空时由原生层读文件并重采样到 16kHz
	TrackPath string
	// Samples 16kHz 单声道音频；非空时优先使用
	Samples []float32
	// Text 逐字以空格分隔的歌词文本
	Text string
}

// AlignHook 强制对齐出口，由装配层注入。
type AlignHook func(ctx context.Context, req AlignRequest) ([]Word, error)

// SeparateHook 人声分离出口，由装配层注入：输入整曲 WAV 路径，
// 返回 16kHz 单声道人声。
type SeparateHook func(ctx context.Context, trackPath string) ([]float32, error)
