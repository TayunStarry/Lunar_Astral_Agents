/**
 * 星月智能 · 桌面端 / 移动端共享连续语音对话
 *
 * 状态机：idle → listening ⇄ capturing → waiting → listening
 *   - waiting 覆盖「上传中 / 等模型推理 / 等 TTS 播放」三种情况，期间完全不收音；
 *   - TTS 播放期间只显示等待，播放结束后留出 AEC 回声收敛时间再恢复；
 *   - 新回复没有 TTS 或关闭自动播放时，推理结束即恢复。
 *
 * AEC + VAD 自动录音发送机制完全一致；各端通过 onUtterance 注入发送逻辑：
 * - 桌面端：本地历史渲染、引用块、离线提示、句柄回填
 * - 移动端：直接发送 Standard 消息
 */
import { fileToRawBase64 } from './utils.js';

const TARGET_RATE = 16000;
const FRAME_SIZE = 1024;
const START_FRAMES = 3;
const END_SILENCE_MS = 800;
const TAIL_KEEP_MS = 200;
const MIN_SPEECH_MS = 250;
const MAX_SPEECH_MS = 30000;
const PREROLL_FRAMES = 5;
const ABS_THRESHOLD = 0.012;
const NOISE_FACTOR = 2.2;
// 播放结束后的静默间隔：给 AEC 留出回声尾音收敛时间
const AI_RESUME_DELAY_MS = 600;
const REPLY_COOLDOWN_MS = 30000;
// 等待自动播放的安全兜底：理论上音频会在播放结束后自行恢复
const REPLY_AUDIO_GUARD_MS = 30000;

export class VoiceChatManager {
	/**
	 * @param {object} options
	 * @param {import('./audio-queue.js').AudioQueueManager} options.audioQueue
	 * @param {(payload:{file:File,wavBlob:Blob,base64Data:string,sampleRate:number})=>Promise<boolean|void>} options.onUtterance
	 *        返回 false 表示未真正发送（如离线），不进入等待回应状态
	 * @param {(state:'idle'|'listening'|'capturing')=>void} [options.onStatusChange]
	 * @param {(type:string, message?:string)=>void} [options.onError]
	 */
	constructor(options = {}) {
		this.audioQueue = options.audioQueue;
		this.onUtterance = options.onUtterance;
		this.onStatusChangeCallback = options.onStatusChange || null;
		this.onErrorCallback = options.onError || null;

		this.enabled = false;
		this.capturing = false;
		this.sending = false;
		/** 录音已结束、正在上传 */
		this.waitingForSend = false;
		/** 已发出语音，等待模型推理结束 */
		this.awaitingReply = false;
		/** 回应音频已到达，等待自动播放结束 */
		this.waitingForReplyAudio = false;
		this.audioGuardTimer = null;
		this.status = 'idle';
		this.lastSentAt = 0;

		this.stream = null;
		this.audioContext = null;
		this.source = null;
		this.processor = null;
		this.muteGain = null;

		this.preroll = [];
		this.frames = [];
		this.aboveCount = 0;
		this.silenceMs = 0;
		this.speechMs = 0;
		this.voicedMs = 0;
		this.noiseFloor = 0.004;
		this.resumeAt = 0;
	}

	async toggle() {
		if (this.enabled) await this.disable();
		else await this.enable();
		return this.enabled;
	}

	async enable() {
		if (this.enabled) return;
		if (!navigator.mediaDevices || !window.AudioContext) {
			this.onErrorCallback?.('unsupported', '当前环境不支持连续语音');
			return;
		}
		try {
			this.stream = await navigator.mediaDevices.getUserMedia({
				audio: {
					// 浏览器 / WebView 的系统级 AEC：设备支持时抵消扬声器回授（本程序与同路输出的其它声音）
					echoCancellation: { ideal: true },
					noiseSuppression: { ideal: true },
					autoGainControl: { ideal: true },
					channelCount: { ideal: 1 },
					latency: { ideal: 0 }
				},
				video: false
			});
		} catch {
			// 部分设备不接受对象形式的约束，退回最基础的音频请求
			try {
				this.stream = await navigator.mediaDevices.getUserMedia({ audio: true });
			} catch {
				this.onErrorCallback?.('not-allowed', '麦克风权限被拒绝，无法开启连续语音');
				return;
			}
		}
		// 再显式声明一次 AEC / 降噪 / 自动增益，尽量覆盖设备默认关闭的情况
		this.stream.getAudioTracks().forEach(track => {
			try {
				track.applyConstraints({
					echoCancellation: true,
					noiseSuppression: true,
					autoGainControl: true
				})?.catch(() => { /* 设备不支持时保持原有配置 */ });
			} catch {
				// 旧版 WebView 可能不支持运行时约束，保持 getUserMedia 的结果
			}
		});
		try {
			this.audioContext = new AudioContext({ sampleRate: TARGET_RATE, latencyHint: 'interactive' });
		} catch {
			this.audioContext = new AudioContext();
		}
		if (this.audioContext.state === 'suspended') await this.audioContext.resume();

		this.source = this.audioContext.createMediaStreamSource(this.stream);
		this.processor = this.audioContext.createScriptProcessor(FRAME_SIZE, 1, 1);
		this.muteGain = this.audioContext.createGain();
		this.muteGain.gain.value = 0; // 采集链路静音，避免自激啸叫
		this.processor.onaudioprocess = e => this.handleFrame(e.inputBuffer.getChannelData(0));
		this.source.connect(this.processor);
		this.processor.connect(this.muteGain);
		this.muteGain.connect(this.audioContext.destination);

		// 设备被拔出 / 权限被回收时自动退出监听
		this.stream.getAudioTracks().forEach(track => {
			track.addEventListener('ended', () => this.disable());
		});

		this.enabled = true;
		this.noiseFloor = 0.004;
		this.resumeAt = 0;
		this.preroll = [];
		this.resetUtterance();
		// 开启时若正在播放语音 / 等待回应，先进入等待，播放结束后再开始收音
		this.notifyStatusChange(this.shouldWait() ? 'waiting' : 'listening');
	}

	async disable() {
		if (!this.enabled && !this.stream) return;
		this.enabled = false;
		this.clearAudioGuard();
		// 关闭连续语音后不再保留等待态：后续回复不重新拉起收音
		this.waitingForSend = false;
		this.awaitingReply = false;
		this.waitingForReplyAudio = false;
		this.resetUtterance();
		this.preroll = [];
		if (this.processor) {
			this.processor.onaudioprocess = null;
			this.processor.disconnect();
			this.processor = null;
		}
		if (this.source) {
			this.source.disconnect();
			this.source = null;
		}
		if (this.muteGain) {
			this.muteGain.disconnect();
			this.muteGain = null;
		}
		if (this.stream) {
			this.stream.getTracks().forEach(track => track.stop());
			this.stream = null;
		}
		if (this.audioContext) {
			this.audioContext.close();
			this.audioContext = null;
		}
		this.notifyStatusChange('idle');
	}

	/**
	 * 月华回应感知：外部收到助手正文时调用。
	 * @param {{hasAudio?:boolean, autoPlay?:boolean}} [options]
	 *   hasAudio 为 true 且 autoPlay 为 true 时，等 TTS 播放结束再恢复收音；
	 *   无音频或关闭自动播放时，推理结束即恢复。
	 */
	notifyAssistantReply({ hasAudio = false, autoPlay = true } = {}) {
		// 未开启连续语音、也没有待处理的语音请求时，完全不影响界面状态
		if (!this.enabled && !this.awaitingReply && !this.waitingForReplyAudio) return;
		this.awaitingReply = false;
		if (hasAudio && autoPlay) {
			this.waitingForReplyAudio = true;
			this.startAudioGuard();
			this.notifyStatusChange('waiting');
			return;
		}
		this.resumeListening();
	}

	/** 音频播放状态变化：队列播空 / 单段播放结束时回调 */
	onAudioPlaybackChange() {
		if (this.isAssistantSpeaking()) {
			if (this.enabled) this.notifyStatusChange('waiting');
			return;
		}
		if (this.waitingForReplyAudio) {
			this.waitingForReplyAudio = false;
			this.awaitingReply = false;
			this.clearAudioGuard();
		}
		if (!this.enabled) return;
		if (this.awaitingReply) {
			this.notifyStatusChange('waiting');
			return;
		}
		this.resumeListening();
	}

	onStatusChange(callback) { this.onStatusChangeCallback = callback; }
	onError(callback) { this.onErrorCallback = callback; }

	notifyStatusChange(state) {
		if (this.status === state) return;
		this.status = state;
		this.onStatusChangeCallback?.(state);
	}

	/** 当前是否必须暂停收音：上传中 / 等模型 / 等播放 / 正在播放 */
	shouldWait() {
		return this.waitingForSend
			|| this.awaitingReply
			|| this.waitingForReplyAudio
			|| this.isAssistantSpeaking();
	}

	/** 恢复收音：留出 AEC 回声收敛时间，再由逐帧检测切回 listening */
	resumeListening() {
		this.waitingForSend = false;
		this.awaitingReply = false;
		this.waitingForReplyAudio = false;
		this.clearAudioGuard();
		if (!this.enabled) {
			this.notifyStatusChange('idle');
			return;
		}
		this.resumeAt = Math.max(this.resumeAt, Date.now() + AI_RESUME_DELAY_MS);
		this.notifyStatusChange('waiting');
	}

	startAudioGuard() {
		this.clearAudioGuard();
		this.audioGuardTimer = setTimeout(() => {
			this.audioGuardTimer = null;
			if (!this.waitingForReplyAudio) return;
			// 播放事件缺失（自动播放被拦截 / 解码失败）时兜底恢复
			this.waitingForReplyAudio = false;
			this.awaitingReply = false;
			this.resumeListening();
		}, REPLY_AUDIO_GUARD_MS);
	}

	clearAudioGuard() {
		if (this.audioGuardTimer) {
			clearTimeout(this.audioGuardTimer);
			this.audioGuardTimer = null;
		}
	}

	resetUtterance() {
		this.capturing = false;
		this.frames = [];
		this.aboveCount = 0;
		this.silenceMs = 0;
		this.speechMs = 0;
		this.voicedMs = 0;
	}

	frameMs() {
		return (FRAME_SIZE / (this.audioContext ? this.audioContext.sampleRate : TARGET_RATE)) * 1000;
	}

	isAssistantSpeaking() {
		if (this.audioQueue?.getStatus) {
			const status = this.audioQueue.getStatus();
			if (status.playing || status.queueLength > 0) return true;
		}
		return !!(this.audioQueue && (this.audioQueue.playing || this.audioQueue.currentSource));
	}

	handleFrame(samples) {
		if (!this.enabled) return;
		const now = Date.now();

		// 上传中 / 等模型推理 / 等 TTS 播放：完全不收音，只显示等待
		if (this.waitingForSend || this.awaitingReply || this.waitingForReplyAudio) {
			if (this.capturing) this.resetUtterance();
			this.notifyStatusChange('waiting');
			return;
		}
		// 本程序正在播放 TTS：暂停收音，播放结束后再留出 AEC 回声收敛时间
		if (this.isAssistantSpeaking()) {
			if (this.capturing) this.resetUtterance();
			this.resumeAt = now + AI_RESUME_DELAY_MS;
			this.notifyStatusChange('waiting');
			return;
		}
		if (now < this.resumeAt) {
			this.notifyStatusChange('waiting');
			return;
		}

		const frameMs = this.frameMs();
		const rms = this.frameRms(samples);
		const threshold = Math.max(ABS_THRESHOLD, this.noiseFloor * NOISE_FACTOR);
		const voiced = rms > threshold;

		if (!this.capturing) {
			this.notifyStatusChange('listening');
			if (!voiced) this.noiseFloor = this.noiseFloor * 0.98 + rms * 0.02;
			this.aboveCount = voiced ? this.aboveCount + 1 : 0;
			this.preroll.push(new Float32Array(samples));
			if (this.preroll.length > PREROLL_FRAMES) this.preroll.shift();
			if (this.aboveCount >= START_FRAMES) this.beginUtterance();
			return;
		}

		this.notifyStatusChange('capturing');
		this.frames.push(new Float32Array(samples));
		this.speechMs += frameMs;
		this.silenceMs = voiced ? 0 : this.silenceMs + frameMs;
		if (voiced) this.voicedMs += frameMs;
		if (this.silenceMs >= END_SILENCE_MS || this.speechMs >= MAX_SPEECH_MS) {
			this.finishUtterance(frameMs);
		}
	}

	frameRms(samples) {
		let sum = 0;
		for (let i = 0; i < samples.length; i++) sum += samples[i] * samples[i];
		return Math.sqrt(sum / samples.length);
	}

	beginUtterance() {
		this.capturing = true;
		this.frames = this.preroll.slice();
		this.preroll = [];
		this.aboveCount = 0;
		this.silenceMs = 0;
		this.speechMs = 0;
		this.voicedMs = START_FRAMES * this.frameMs();
		this.notifyStatusChange('capturing');
	}

	finishUtterance(frameMs) {
		const sampleRate = this.audioContext ? this.audioContext.sampleRate : TARGET_RATE;
		this.capturing = false;
		const dropFrames = Math.max(0, Math.floor((this.silenceMs - TAIL_KEEP_MS) / frameMs));
		if (dropFrames > 0) this.frames.splice(Math.max(this.frames.length - dropFrames, 0), dropFrames);
		const frames = this.frames;
		const voicedMs = this.voicedMs;
		this.resetUtterance();
		this.preroll = [];
		if (voicedMs < MIN_SPEECH_MS) {
			// 过短的气声不发送，直接回到监听
			this.notifyStatusChange(this.enabled ? 'listening' : 'idle');
			return;
		}
		// 语音一旦进入发送流程就显示等待，后续不再收音也不报错
		this.waitingForSend = true;
		this.notifyStatusChange('waiting');
		this.sendUtterance(frames, sampleRate);
	}

	canSendNow() {
		return !this.awaitingReply || (Date.now() - this.lastSentAt) >= REPLY_COOLDOWN_MS;
	}

	async sendUtterance(frames, sampleRate) {
		if (this.sending) return;
		if (!this.canSendNow()) {
			// 等待期间已停止收音，正常不会走到这里；保持等待而不是弹错误
			this.notifyStatusChange('waiting');
			this.waitingForSend = false;
			return;
		}
		if (!this.onUtterance) {
			this.onErrorCallback?.('send-failed', '未配置语音发送逻辑');
			this.resumeListening();
			return;
		}
		this.sending = true;
		try {
			const wavBlob = this.encodeWavBlob(this.flattenFrames(frames), sampleRate);
			const stamp = new Date().toTimeString().slice(0, 8).replace(/:/g, '');
			const file = new File([wavBlob], `语音_${stamp}.wav`, { type: 'audio/wav' });
			const base64Data = await fileToRawBase64(file);
			const sent = await this.onUtterance({ file, wavBlob, base64Data, sampleRate });
			if (sent !== false) {
				this.lastSentAt = Date.now();
				if (this.enabled) {
					this.awaitingReply = true;
					this.notifyStatusChange('waiting');
				}
			} else {
				// 离线等未真正发送：静默恢复监听，不进入等待
				this.resumeListening();
			}
		} catch (err) {
			this.onErrorCallback?.('send-failed', err?.message || '语音发送失败');
			this.resumeListening();
		} finally {
			this.sending = false;
			this.waitingForSend = false;
		}
	}

	flattenFrames(frames) {
		const total = frames.reduce((n, f) => n + f.length, 0);
		const samples = new Float32Array(total);
		let offset = 0;
		for (const frame of frames) {
			samples.set(frame, offset);
			offset += frame.length;
		}
		return samples;
	}

	encodeWavBlob(samples, sampleRate) {
		const buffer = new ArrayBuffer(44 + samples.length * 2);
		const view = new DataView(buffer);
		this.writeString(view, 0, 'RIFF');
		view.setUint32(4, 36 + samples.length * 2, true);
		this.writeString(view, 8, 'WAVE');
		this.writeString(view, 12, 'fmt ');
		view.setUint32(16, 16, true);
		view.setUint16(20, 1, true);
		view.setUint16(22, 1, true);
		view.setUint32(24, sampleRate, true);
		view.setUint32(28, sampleRate * 2, true);
		view.setUint16(32, 2, true);
		view.setUint16(34, 16, true);
		this.writeString(view, 36, 'data');
		view.setUint32(40, samples.length * 2, true);
		let offset = 44;
		for (let i = 0; i < samples.length; i++, offset += 2) {
			const s = Math.max(-1, Math.min(1, samples[i]));
			view.setInt16(offset, s < 0 ? s * 0x8000 : s * 0x7FFF, true);
		}
		return new Blob([view], { type: 'audio/wav' });
	}

	writeString(view, offset, str) {
		for (let i = 0; i < str.length; i++) {
			view.setUint8(offset + i, str.charCodeAt(i));
		}
	}
}
