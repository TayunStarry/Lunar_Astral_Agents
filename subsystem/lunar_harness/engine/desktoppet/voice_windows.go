//go:build windows

package desktoppet

// voice_windows.go 悬浮精灵的原生语音对话：
// WinMM waveIn 采集（能量 VAD）→ /write/message 内联 WAV → /ws 接收回复与 TTS → 播放后继续收音。

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/config"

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

// toggleVoice 右键菜单「语音通话」：开启 / 结束连续语音对话。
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

// voiceRunning 语音会话是否开启（菜单文案用）。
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

// ==== 录音 → 发送 ====

func (r *wavRecorder) start() {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return
	}
	r.running = true
	r.mu.Unlock()
	go r.loop()
}

func (r *wavRecorder) stop() {
	r.mu.Lock()
	r.running = false
	r.mu.Unlock()
}

func (r *wavRecorder) setPaused(value bool) {
	r.mu.Lock()
	r.paused = value
	r.mu.Unlock()
}

func (r *wavRecorder) isPaused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused
}

func (r *wavRecorder) isRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// loop 打开 waveIn 持续采集，按帧送入 VAD；一句话结束后交给会话发送。
func (r *wavRecorder) loop() {
	event, _, _ := procCreateEventW.Call(0, 0, 0, 0)
	if event == 0 {
		r.fail("无法创建录音事件")
		return
	}
	defer procCloseHandle.Call(event)

	format := waveFormatEx{
		formatTag:      1, // WAVE_FORMAT_PCM
		channels:       1,
		samplesPerSec:  voiceSampleRate,
		avgBytesPerSec: voiceSampleRate * 2,
		blockAlign:     2,
		bitsPerSample:  16,
	}
	var handle uintptr
	if result, _, _ := procWaveInOpen.Call(uintptr(unsafe.Pointer(&handle)), waveMapper,
		uintptr(unsafe.Pointer(&format)), event, 0, callbackEvent); result != 0 {
		r.fail("麦克风打开失败")
		return
	}

	frameBytes := voiceFrameSamples * 2
	const bufferCount = 8
	buffers := make([][]byte, bufferCount)
	headers := make([]waveHdr, bufferCount)
	for i := 0; i < bufferCount; i++ {
		buffers[i] = make([]byte, frameBytes)
		headers[i].lpData = uintptr(unsafe.Pointer(&buffers[i][0]))
		headers[i].dwBufferLength = uint32(frameBytes)
		procWaveInPrepareHeader.Call(handle, uintptr(unsafe.Pointer(&headers[i])), unsafe.Sizeof(headers[i]))
		procWaveInAddBuffer.Call(handle, uintptr(unsafe.Pointer(&headers[i])), unsafe.Sizeof(headers[i]))
	}
	procWaveInStart.Call(handle)

	r.session.pet.postState(petStateIdle)
	state := &vadState{noiseFloor: 0.004}
	for r.isRunning() {
		procWaitForSingleObject.Call(event, 100)
		paused := r.isPaused()
		for i := 0; i < bufferCount; i++ {
			if headers[i].dwFlags&whdrDone == 0 {
				continue
			}
			length := int(headers[i].dwBytesRecorded)
			if length > frameBytes {
				length = frameBytes
			}
			if paused {
				state.reset()
			} else if length > 0 {
				frame := append([]byte(nil), buffers[i][:length]...)
				wasSpeaking := state.speaking
				if wav := state.push(frame); len(wav) > 0 {
					r.session.onUtterance(wav)
				} else if !wasSpeaking && state.speaking {
					r.session.pet.postState(petStateVoiceCapturing)
				}
			}
			headers[i].dwBytesRecorded = 0
			procWaveInAddBuffer.Call(handle, uintptr(unsafe.Pointer(&headers[i])), unsafe.Sizeof(headers[i]))
		}
	}

	procWaveInStop.Call(handle)
	procWaveInReset.Call(handle)
	for i := 0; i < bufferCount; i++ {
		procWaveInUnprepare.Call(handle, uintptr(unsafe.Pointer(&headers[i])), unsafe.Sizeof(headers[i]))
	}
	procWaveInClose.Call(handle)
}

func (r *wavRecorder) fail(reason string) {
	r.mu.Lock()
	r.running = false
	r.mu.Unlock()
	// 硬失败：结束会话并让菜单恢复未开启状态
	go func() {
		voiceMu.Lock()
		if activeVoice == r.session {
			activeVoice = nil
		}
		voiceMu.Unlock()
		r.session.stop()
		r.session.pet.postState(petStateVoiceFailure)
	}()
}

// onUtterance 一段话结束：暂停收音、立即发送、等待回复。
func (s *voiceSession) onUtterance(wav []byte) {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.awaiting = true
	if s.replyTimer != nil {
		s.replyTimer.Stop()
	}
	s.replyTimer = time.AfterFunc(voiceReplyGuardMS*time.Millisecond, func() {
		s.mu.Lock()
		s.awaiting = false
		s.replyTimer = nil
		s.mu.Unlock()
		s.resumeLater()
	})
	s.mu.Unlock()

	s.recorder.setPaused(true)
	s.pet.postState(petStateWaiting)
	go func() {
		if err := sendUserAudio(wav); err == nil {
			return
		}
		s.mu.Lock()
		s.awaiting = false
		s.mu.Unlock()
		s.resumeLater()
	}()
}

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
