/**
 * 星月智能 · 安卓端 — 输入区
 *
 * 负责文本、草稿、待发送附件、引用条与连续语音条；
 * 真正的发送流程在 app.js（需要历史视图、用户名与状态回填）。
 */

import { FilePreviewManager } from './file-manager.js';
import { stripDisplayPrefix } from '/assets/core/avatar.js';
import { formatFileSize } from './files.js';

const DRAFT_KEY = 'lunar.android.draft';
const MAX_QUOTES = 5;

function safeReadDraft() {
	try {
		return localStorage.getItem(DRAFT_KEY) || '';
	} catch {
		return '';
	}
}

function safeWriteDraft(value) {
	try {
		if (value) localStorage.setItem(DRAFT_KEY, value);
		else localStorage.removeItem(DRAFT_KEY);
	} catch {
		// 隐私模式 / 配额不可用时只影响草稿持久化
	}
}

export class Composer {
	/**
	 * @param {object} options
	 * @param {()=>void} options.onChange
	 * @param {(message:string)=>void} options.onError
	 */
	constructor(options = {}) {
		this.onChange = options.onChange || null;
		this.onError = options.onError || null;

		this.input = document.getElementById('messageInput');
		this.sendBtn = document.getElementById('sendBtn');
		this.attachBtn = document.getElementById('attachBtn');
		this.voiceBtn = document.getElementById('voiceBtn');
		this.voiceStrip = document.getElementById('voiceStrip');
		this.voiceText = document.getElementById('voiceStripText');
		this.voiceStop = document.getElementById('voiceStopBtn');
		this.pendingEl = document.getElementById('pendingFiles');
		this.quoteTray = document.getElementById('quoteTray');
		this.quoteList = document.getElementById('quoteTrayList');
		this.quoteClear = document.getElementById('quoteClearBtn');
		this.fileInput = document.getElementById('fileInput');

		this.quotes = [];
		this.sending = false;
		this.voiceState = 'idle';
		this.composing = false;

		this.fileManager = new FilePreviewManager(
			this.pendingEl,
			message => this.onError?.(message),
			() => this.refresh()
		);

		this.bind();
		this.restoreDraft();
		this.refresh();
	}

	bind() {
		this.input?.addEventListener('input', () => {
			this.autoResize();
			this.refresh();
			this.persistDraft();
		});

		this.input?.addEventListener('compositionstart', () => {
			this.composing = true;
		});
		this.input?.addEventListener('compositionend', () => {
			this.composing = false;
		});

		this.input?.addEventListener('keydown', event => {
			if (event.key !== 'Enter' || event.shiftKey) return;
			if (this.composing || event.isComposing) return;
			event.preventDefault();
			this.onSendRequested?.();
		});

		this.attachBtn?.addEventListener('click', () => this.onAttachRequested?.());

		this.quoteClear?.addEventListener('click', () => this.clearQuotes());
		this.voiceStop?.addEventListener('click', () => this.onVoiceStop?.());

		this.fileInput?.addEventListener('change', event => {
			const files = Array.from(event.target.files || []);
			if (files.length) this.fileManager.handleFileSelect(files);
			event.target.value = '';
		});
	}

	/** 发送按钮由 app 注入（避免 Composer 依赖 socket） */
	setSendHandler(handler) {
		this.onSendRequested = handler;
		this.sendBtn?.addEventListener('click', () => handler());
	}

	setAttachHandler(handler) {
		this.onAttachRequested = handler;
	}

	setVoiceStopHandler(handler) {
		this.onVoiceStop = handler;
	}

	restoreDraft() {
		const draft = safeReadDraft();
		if (!draft || !this.input) return;
		this.input.value = draft;
		this.autoResize();
	}

	persistDraft() {
		safeWriteDraft(this.input?.value || '');
	}

	get text() {
		return (this.input?.value || '').trim();
	}

	get hasFiles() {
		return this.fileManager.previews.length > 0;
	}

	get hasContent() {
		return !!this.text || this.hasFiles;
	}

	autoResize() {
		if (!this.input) return;
		this.input.style.height = 'auto';
		this.input.style.height = `${Math.min(this.input.scrollHeight, 118)}px`;
	}

	refresh() {
		const hasContent = this.hasContent;
		const voiceActive = this.voiceState !== 'idle';
		if (this.sendBtn) this.sendBtn.hidden = !hasContent;
		if (this.voiceBtn) this.voiceBtn.hidden = hasContent || voiceActive;
		if (this.attachBtn) this.attachBtn.hidden = voiceActive;
		this.onChange?.(hasContent);
	}

	/** 选择附件：由附件面板的三个入口调用 */
	pickFiles(accept, multiple) {
		if (!this.fileInput) return;
		this.fileInput.accept = accept || '*/*';
		if (multiple) this.fileInput.setAttribute('multiple', '');
		else this.fileInput.removeAttribute('multiple');
		this.fileInput.click();
	}

	describeAttachments() {
		const previews = this.fileManager.previews;
		if (previews.some(preview => preview.type === 'image')) return '发送了一张图片';
		if (previews.some(preview => preview.type === 'video')) return '发送了一段视频';
		if (previews.some(preview => preview.type === 'audio')) return '发送了一段语音';
		return '发送了附件';
	}

	/**
	 * 发送前快照：文本、附件、引用。
	 * 附件在调用后仍保留，成功时再由 clearAfterSend 释放。
	 */
	snapshot() {
		const text = this.text || (this.hasFiles ? this.describeAttachments() : '');
		return {
			text,
			previews: this.fileManager.previews.slice(),
			quotes: this.quoteSnapshots()
		};
	}

	/** 本地即时气泡的附件预览（独立 blob URL，清空输入不会撤销） */
	buildOptimisticAttachments(previews) {
		return previews.map(preview => {
			if (preview.type === 'image' || preview.type === 'video' || preview.type === 'audio') {
				return {
					type: preview.type,
					src: URL.createObjectURL(preview.file),
					label: preview.name
				};
			}
			return { type: 'file', label: preview.name, size: formatFileSize(preview.file.size) };
		});
	}

	optimisticCategories(text, previews) {
		const categories = new Set();
		if (text) categories.add('text');
		previews.forEach(preview => {
			if (preview.type === 'image' || preview.type === 'video') categories.add('image');
			else if (preview.type === 'audio') categories.add('voice');
			else categories.add('file');
		});
		if (!categories.size) categories.add('text');
		return Array.from(categories);
	}

	clearAfterSend() {
		if (this.input) this.input.value = '';
		this.autoResize();
		this.fileManager.clearFilePreviews();
		this.clearQuotes();
		safeWriteDraft('');
		this.refresh();
	}

	setSending(sending) {
		this.sending = sending;
		if (!this.sendBtn) return;
		this.sendBtn.disabled = sending;
		this.sendBtn.innerHTML = sending
			? '<span class="loading-indicator"></span>'
			: '<i class="fas fa-paper-plane"></i>';
	}

	// ==== 引用 ====

	quoteSnapshot(record, identity) {
		const audio = (record.attachments || []).find(item => item?.type === 'audio' && (item.handle || item.text || item.src));
		return {
			id: record.id || '',
			role: record.role || 'assistant',
			sender: identity?.name || (record.role === 'user' ? '我' : '月华'),
			content: stripDisplayPrefix(record.content || '', record.role),
			categories: Array.isArray(record.categories) ? record.categories : [],
			audio_handle: audio?.handle || record.audioHandle || '',
			text: audio?.text || ''
		};
	}

	addQuote(record, identity) {
		if (!record) return;
		const index = this.quotes.findIndex(item => item.id && item.id === record.id);
		if (index >= 0) {
			this.quotes.splice(index, 1);
		} else {
			if (this.quotes.length >= MAX_QUOTES) {
				this.onError?.(`最多同时引用 ${MAX_QUOTES} 条消息`);
				return;
			}
			this.quotes.push(this.quoteSnapshot(record, identity));
		}
		this.renderQuotes();
		this.input?.focus({ preventScroll: true });
	}

	clearQuotes() {
		this.quotes = [];
		this.renderQuotes();
	}

	quoteSnapshots() {
		return this.quotes.slice();
	}

	buildQuoteBlock() {
		if (!this.quotes.length) return null;
		return { type: 'quote', quote: { messages: this.quotes.slice() } };
	}

	/** 引用预览：正文 → 语音转写 → 媒体类型 */
	previewOf(quote) {
		if (quote.text) return `[语音] ${quote.text}`;
		const content = String(quote.content || '').replace(/\s+/g, ' ').trim();
		if (content) {
			const runes = Array.from(content);
			return runes.length > 56 ? `${runes.slice(0, 56).join('')}…` : content;
		}
		const categories = quote.categories || [];
		if (categories.includes('image')) return '[图片]';
		if (categories.includes('video')) return '[视频]';
		if (categories.includes('voice')) return '[语音]';
		if (categories.includes('music')) return '[音乐]';
		if (categories.includes('file')) return '[文件]';
		return '[消息]';
	}

	renderQuotes() {
		if (!this.quoteTray || !this.quoteList) return;
		if (!this.quotes.length) {
			this.quoteTray.hidden = true;
			this.quoteList.innerHTML = '';
			return;
		}
		this.quoteTray.hidden = false;
		this.quoteList.innerHTML = '';
		this.quotes.forEach((quote, index) => {
			const chip = document.createElement('div');
			chip.className = 'quote-chip';
			const sender = document.createElement('span');
			sender.className = 'quote-chip-sender';
			sender.textContent = quote.sender || '消息';
			const text = document.createElement('span');
			text.className = 'quote-chip-text';
			text.textContent = this.previewOf(quote);
			const remove = document.createElement('button');
			remove.type = 'button';
			remove.className = 'quote-chip-remove';
			remove.innerHTML = '<i class="fas fa-times"></i>';
			remove.title = '取消引用';
			remove.addEventListener('click', () => {
				this.quotes.splice(index, 1);
				this.renderQuotes();
			});
			chip.appendChild(sender);
			chip.appendChild(text);
			chip.appendChild(remove);
			this.quoteList.appendChild(chip);
		});
	}

	// ==== 连续语音 ====

	setVoiceState(state) {
		this.voiceState = state;
		if (!this.voiceStrip || !this.input) return;
		const active = state !== 'idle';
		this.voiceStrip.hidden = !active;
		this.input.hidden = active;
		this.voiceBtn?.classList.toggle('voice-active', active);
		if (!active) {
			this.voiceText && (this.voiceText.textContent = '正在聆听…');
			this.refresh();
			return;
		}
		if (this.voiceText) {
			this.voiceText.textContent = state === 'capturing'
				? '正在听你说…'
				: state === 'waiting' ? '正在回应…' : '正在聆听…';
		}
		this.refresh();
	}

	setVoiceEnabled(enabled) {
		this.voiceBtn?.classList.toggle('voice-active', enabled);
	}

	focus() {
		this.input?.focus({ preventScroll: true });
	}
}
