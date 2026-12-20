//go:build windows

package desktoppet

// voice_record_windows.go WinMM 录音采集循环与语音识别提交。

import (
	"time"
	"unsafe"
)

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
		r.fail()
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
		r.fail()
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

func (r *wavRecorder) fail() {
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
