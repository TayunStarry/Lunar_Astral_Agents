package priorirouting

import "fmt"

// AudioMarker 原生层在聊天模板里为音频片段插入的占位标记；它会被替换成
// ASR 音频塔经 audio adapter 投影后的 Qwen3.5 token 序列。
const AudioMarker = "<__audio__>"

// AudioTokenKind 音频投影后的 token 类别（不是词表 tokenizer 的文本 token）。
type AudioTokenKind string

const (
	AudioTokenBegin       AudioTokenKind = "audio_start"
	AudioTokenPlaceholder AudioTokenKind = "audio_pad"
	AudioTokenEnd         AudioTokenKind = "audio_end"
)

// BuildAudioTokenSequence 返回一次音频投影在 Qwen3.5 提示词中占据的 token 布局：
// 起始边界 → 连续 encoderTokens 个投影占位 → 结束边界。
//
// 该序列直接由 ASR mmproj 输出经 audio adapter 映射得到，中间不插入任何文本
// token（即不存在「音频转写文本 → 再分词为文本 token」的二段路径）。
func BuildAudioTokenSequence(encoderTokens int) ([]AudioTokenKind, error) {
	if encoderTokens <= 0 {
		return nil, fmt.Errorf("音频投影 token 数必须为正: %d", encoderTokens)
	}
	seq := make([]AudioTokenKind, 0, encoderTokens+2)
	seq = append(seq, AudioTokenBegin)
	for i := 0; i < encoderTokens; i++ {
		seq = append(seq, AudioTokenPlaceholder)
	}
	seq = append(seq, AudioTokenEnd)
	return seq, nil
}

// IsDirectAudioProjection 校验一段投影 token 序列是否全部由音频边界与占位组成，
// 没有混入文本 token；用于回归测试与宿主侧自检。
func IsDirectAudioProjection(seq []AudioTokenKind) bool {
	if len(seq) < 3 {
		return false
	}
	if seq[0] != AudioTokenBegin || seq[len(seq)-1] != AudioTokenEnd {
		return false
	}
	for _, kind := range seq[1 : len(seq)-1] {
		if kind != AudioTokenPlaceholder {
			return false
		}
	}
	return true
}
