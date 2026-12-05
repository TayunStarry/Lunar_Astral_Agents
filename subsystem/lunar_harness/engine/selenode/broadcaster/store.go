package broadcaster

// store.go TTS 音频落盘：聊天记录只保存可回放的 URL，不再内联 base64。
//
// 合成结果按内容哈希命名、直接写入 local_data/multimedia 根目录，与其它媒体产出一致；
// 根目录媒体由资源库 GC 统一按引用情况回收（子目录不参与 GC）。
// 消息记录、前端播放与历史复读统一使用 /file/read/multimedia/... 路径。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"LunarSubsystem/LunarHarness/engine/persistence"
)

const (
	// ttsAudioDir 合成音频相对 LocalDir 的目录（必须是 multimedia 根目录，才能被 GC 覆盖）
	ttsAudioDir = "multimedia"
	// fileReadPrefix 前端读取本地文件的前缀
	fileReadPrefix = "/file/read/"
)

// PersistWAV 把 WAV 字节按内容哈希落盘，返回相对 LocalDir 的路径与可播放 URL。
func PersistWAV(wav []byte) (string, string, error) {
	if len(wav) == 0 {
		return "", "", fmt.Errorf("音频数据为空")
	}
	sum := sha256.Sum256(wav)
	name := "tts-" + hex.EncodeToString(sum[:]) + ".wav"
	rel := ttsAudioDir + "/" + name
	if err := persistence.WriteFileAtomic(rel, wav); err != nil {
		return "", "", fmt.Errorf("TTS 音频落盘失败: %w", err)
	}
	return rel, fileReadPrefix + rel, nil
}

// SynthesizeAudioURL 合成语音并落盘，返回可回放的 /file/read URL。
//
// 人格层推送与聊天记录都使用该入口：消息里只保留 URL，避免把整段 base64 写进
// database/messages.json；前端播放与 TTS 复读直接请求该 URL。
func SynthesizeAudioURL(req TTSRequest) (string, error) {
	encoded, err := SynthesizeBase64(req)
	if err != nil {
		return "", err
	}
	wav, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("TTS 音频解码失败: %w", err)
	}
	_, url, err := PersistWAV(wav)
	return url, err
}
