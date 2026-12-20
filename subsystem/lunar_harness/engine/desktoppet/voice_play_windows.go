//go:build windows

package desktoppet

// voice_play_windows.go 悬浮窗 TTS 播放队列、音频加载与能量 VAD。

import (
	"bytes"
	"encoding/base64"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/config"
)

// ==== 悬浮窗自带 TTS 播放 ====

// startPetTTSPlayer 启动悬浮窗的 TTS 播放队列：
// 网页聊天端关闭、悬浮窗仍在运行时，由这里接手播放合成好的语音。
func (p *petWindow) startPetTTSPlayer() {
	queue := make(chan string, 8)
	stop := make(chan struct{})
	petMu.Lock()
	p.ttsQueue = queue
	p.ttsStop = stop
	petMu.Unlock()

	go func() {
		for {
			select {
			case <-stop:
				return
			case source := <-queue:
				data, err := loadAudioSource(source)
				if err == nil && len(data) > 0 {
					playWAV(data)
				}
			}
		}
	}()
}

// enqueueTTS 排队播放一段 TTS（队列满时丢弃最旧的一条，保证最新语音可播）。
func (p *petWindow) enqueueTTS(source string) {
	petMu.Lock()
	queue := p.ttsQueue
	petMu.Unlock()
	if queue == nil {
		return
	}
	select {
	case queue <- source:
	default:
		select {
		case <-queue:
		default:
		}
		select {
		case queue <- source:
		default:
		}
	}
}

// stopPetTTSPlayer 停止 TTS 播放协程并中断当前音频。
func (p *petWindow) stopPetTTSPlayer() {
	petMu.Lock()
	stop := p.ttsStop
	p.ttsStop = nil
	p.ttsQueue = nil
	petMu.Unlock()
	if stop != nil {
		close(stop)
	}
	procPlaySoundW.Call(0, 0, 0)
}

// ==== TTS 播放 ====

// loadAudioSource 读取 TTS 音频：本地路由 / 远程地址 / 历史 base64。
func loadAudioSource(source string) ([]byte, error) {
	switch {
	case strings.HasPrefix(source, "/"):
		return fetchBytes(config.LocalBaseURL() + source)
	case strings.HasPrefix(source, "http://"), strings.HasPrefix(source, "https://"):
		return fetchBytes(source)
	default:
		return base64.StdEncoding.DecodeString(source)
	}
}

func fetchBytes(url string) ([]byte, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, io.ErrUnexpectedEOF
	}
	return io.ReadAll(resp.Body)
}

// playWAV 同步播放内存中的 WAV（在独立协程中调用）。
func playWAV(data []byte) {
	if len(data) < 44 {
		return
	}
	procPlaySoundW.Call(uintptr(unsafe.Pointer(&data[0])), 0, sndMemory|sndSync|sndNoDefault)
}

// ==== VAD ====

// push 送入一帧 PCM（2048 字节），返回完整的一句话 WAV（未结束时返回 nil）。
func (v *vadState) push(frame []byte) []byte {
	rms := normalizedRMS(frame)
	threshold := math.Max(voiceAbsThreshold, v.noiseFloor*voiceNoiseFactor)

	if !v.speaking {
		if rms < threshold {
			v.noiseFloor = math.Max(voiceMinNoiseFloor, v.noiseFloor*0.95+rms*0.05)
		}
		v.preroll = append(v.preroll, frame)
		if len(v.preroll) > voicePrerollFrames {
			v.preroll = v.preroll[1:]
		}
		if rms > threshold {
			v.aboveCount++
		} else {
			v.aboveCount = 0
		}
		if v.aboveCount >= voiceStartFrames {
			v.speaking = true
			v.utterance = append(v.utterance, v.preroll...)
			v.preroll = nil
			v.speechMs = int64(len(v.utterance)) * voiceFrameMS
			v.voicedMs = v.speechMs
			v.silenceMs = 0
		}
		return nil
	}

	v.utterance = append(v.utterance, frame)
	v.speechMs += voiceFrameMS
	if rms > threshold {
		v.voicedMs += voiceFrameMS
		v.silenceMs = 0
	} else {
		v.silenceMs += voiceFrameMS
	}
	enoughSilence := v.silenceMs >= voiceEndSilenceMS+voiceTailKeepMS
	longEnough := v.speechMs >= voiceMaxSpeechMS
	if (enoughSilence && v.voicedMs >= voiceMinSpeechMS) || longEnough {
		wav := encodeWAV(v.utterance)
		noiseFloor := v.noiseFloor
		*v = vadState{noiseFloor: noiseFloor}
		return wav
	}
	return nil
}

// reset 丢弃当前帧状态（暂停期间不累积）。
func (v *vadState) reset() {
	noiseFloor := v.noiseFloor
	*v = vadState{noiseFloor: noiseFloor}
}

// normalizedRMS 归一化均方根（0~1）。
func normalizedRMS(frame []byte) float64 {
	const sampleSize = 2
	count := len(frame) / sampleSize
	if count == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < count; i++ {
		value := int16(uint16(frame[i*2]) | uint16(frame[i*2+1])<<8)
		normalized := float64(value) / 32768.0
		sum += normalized * normalized
	}
	return math.Sqrt(sum / float64(count))
}

// encodeWAV 16bit 单声道 PCM 套 44 字节 RIFF 头。
func encodeWAV(frames [][]byte) []byte {
	size := 0
	for _, frame := range frames {
		size += len(frame)
	}
	if size == 0 {
		return nil
	}
	buf := bytes.NewBuffer(make([]byte, 0, 44+size))
	writeU32 := func(value uint32) {
		buf.Write([]byte{byte(value), byte(value >> 8), byte(value >> 16), byte(value >> 24)})
	}
	writeU16 := func(value uint16) {
		buf.Write([]byte{byte(value), byte(value >> 8)})
	}
	buf.WriteString("RIFF")
	writeU32(uint32(36 + size))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	writeU32(16)
	writeU16(1)
	writeU16(1)
	writeU32(voiceSampleRate)
	writeU32(voiceSampleRate * 2)
	writeU16(2)
	writeU16(16)
	buf.WriteString("data")
	writeU32(uint32(size))
	for _, frame := range frames {
		buf.Write(frame)
	}
	return buf.Bytes()
}
