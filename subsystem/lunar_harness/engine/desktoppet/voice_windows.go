//go:build windows

package desktoppet

// voice_windows.go 悬浮精灵原生语音会话：WinMM 绑定、长连接回复与 TTS 调度。

import (
	"encoding/json"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// ==== WinMM / kernel32 ====
var (
	winmm = syscall.NewLazyDLL("winmm.dll")

	procWaveInOpen          = winmm.NewProc("waveInOpen")
	procWaveInPrepareHeader = winmm.NewProc("waveInPrepareHeader")
	procWaveInUnprepare     = winmm.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer     = winmm.NewProc("waveInAddBuffer")
	procWaveInStart         = winmm.NewProc("waveInStart")
	procWaveInStop          = winmm.NewProc("waveInStop")
	procWaveInReset         = winmm.NewProc("waveInReset")
	procWaveInClose         = winmm.NewProc("waveInClose")
	procPlaySoundW          = winmm.NewProc("PlaySoundW")

	procCreateEventW        = kernel32.NewProc("CreateEventW")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle         = kernel32.NewProc("CloseHandle")
)

// ==== WinMM 常量与结构 ====
const (
	waveMapper    = 0xFFFFFFFF
	callbackEvent = 0x00050000
	whdrDone      = 0x00000001

	sndSync      = 0x00000000
	sndNoDefault = 0x00000002
	sndMemory    = 0x00000004
)

type waveFormatEx struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	cbSize         uint16
}

type waveHdr struct {
	lpData          uintptr
	dwBufferLength  uint32
	dwBytesRecorded uint32
	dwUser          uintptr
	dwFlags         uint32
	dwLoops         uint32
	lpNext          uintptr
	reserved        uintptr
}

// ==== 会话开关 ====

// toggleVoice 设置面板「语音通话」：开启 / 结束连续语音对话。
func toggleVoice(p *petWindow) {
	voiceMu.Lock()
	current := activeVoice
	if current != nil {
		activeVoice = nil
		voiceMu.Unlock()
		current.stop()
		return
	}
	session := &voiceSession{pet: p, tts: make(chan string, 8)}
	session.recorder = &wavRecorder{session: session}
	activeVoice = session
	voiceMu.Unlock()
	session.start()
}

// voiceRunning 语音会话是否开启（设置面板状态展示用）。
func voiceRunning() bool {
	voiceMu.Lock()
	defer voiceMu.Unlock()
	return activeVoice != nil
}

// stopVoiceForPet 关闭悬浮精灵时结束其语音会话，避免麦克风与长连接残留。
func stopVoiceForPet(p *petWindow) {
	voiceMu.Lock()
	current := activeVoice
	if current == nil || current.pet != p {
		voiceMu.Unlock()
		return
	}
	activeVoice = nil
	voiceMu.Unlock()
	current.stop()
}

func (s *voiceSession) start() {
	s.mu.Lock()
	s.running = true
	s.mu.Unlock()
	go s.runChannel()
	go s.runTTS()
	s.recorder.start()
	s.pet.postState(petStateVoiceListening)
}

func (s *voiceSession) stop() {
	s.mu.Lock()
	s.running = false
	s.awaiting = false
	if s.replyTimer != nil {
		s.replyTimer.Stop()
		s.replyTimer = nil
	}
	s.mu.Unlock()
	s.recorder.stop()
	procPlaySoundW.Call(0, 0, 0) // 立即中断正在播放的 TTS
	s.pet.postState(petStateVoiceIdle)
	s.pet.postState(petStateIdle)
}

func (s *voiceSession) isRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// ==== 长连接：回复与 TTS ====

func (s *voiceSession) runChannel() {
	for s.isRunning() {
		conn, _, err := websocket.DefaultDialer.Dial(wsEndpoint(channelMessageTerminal), nil)
		if err != nil {
			if !s.sleep(2 * time.Second) {
				return
			}
			continue
		}
		for s.isRunning() {
			_, data, err := conn.ReadMessage()
			if err != nil {
				break
			}
			s.handleFrame(data)
		}
		conn.Close()
		if !s.sleep(2 * time.Second) {
			return
		}
	}
}

func (s *voiceSession) sleep(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !s.isRunning() {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return s.isRunning()
}

// handleFrame 只消费 context 帧：有 TTS 就播放，正式收尾且无音频时恢复收音。
func (s *voiceSession) handleFrame(data []byte) {
	var frame struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &frame) != nil || frame.Type != "context" {
		return
	}
	var ctx wsContext
	if json.Unmarshal(frame.Data, &ctx) != nil {
		return
	}
	if strings.TrimSpace(ctx.Audio) != "" {
		s.clearAwaiting()
		select {
		case s.tts <- ctx.Audio:
		default:
			// 队列满时丢弃最旧的一条，避免阻塞长连接
			select {
			case <-s.tts:
			default:
			}
			select {
			case s.tts <- ctx.Audio:
			default:
			}
		}
		return
	}
	if !ctx.Auto {
		s.clearAwaiting()
		s.resumeLater()
	}
}

func (s *voiceSession) clearAwaiting() {
	s.mu.Lock()
	s.awaiting = false
	if s.replyTimer != nil {
		s.replyTimer.Stop()
		s.replyTimer = nil
	}
	s.mu.Unlock()
}

// runTTS 串行下载并播放 TTS，全部播完后恢复收音。
func (s *voiceSession) runTTS() {
	for s.isRunning() {
		select {
		case source := <-s.tts:
			data, err := loadAudioSource(source)
			if err == nil && len(data) > 0 {
				s.mu.Lock()
				s.playing = true
				s.mu.Unlock()
				playWAV(data)
				s.mu.Lock()
				s.playing = false
				s.mu.Unlock()
			}
			s.resumeLater()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// resumeLater 在没有等待回复、没有播放任务时恢复录音。
func (s *voiceSession) resumeLater() {
	time.AfterFunc(voiceResumeDelayMS*time.Millisecond, func() {
		s.mu.Lock()
		canResume := s.running && !s.awaiting && !s.playing && len(s.tts) == 0
		s.mu.Unlock()
		if !canResume {
			return
		}
		s.recorder.setPaused(false)
		s.pet.postState(petStateVoiceListening)
		s.pet.postState(petStateIdle)
	})
}
