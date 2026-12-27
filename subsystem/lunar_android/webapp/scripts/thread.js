/**
 * 星月智能 · 安卓端 — 消息线程
 *
 * 消息 DOM 的每一块都来自共享渲染层：
 *   文本 / 图片 / 视频 / 音频 / 语音转写 / 文件 / 音乐卡
 *   → /assets/core/message-view.js
 *   身份与头像 → /assets/core/avatar.js
 *   文档入口 → /assets/core/html-viewer.js
 *
 * 本文件只负责安卓端特有的组装：日期分隔、同发言人合并、消息手势、
 * 发送状态与引用块。主控端与访客端使用同一套内容块，因此气泡里的
 * 媒体、Markdown、音乐卡表现完全一致。
 */

import {
	resolveMessageIdentity,
	parseSenderPrefix
} from '/assets/core/avatar.js';
import {
	buildTextBlock,
	buildImageBlock,
	buildVideoBlock,
	buildAudioBlock,
	buildVoiceTranscriptBlock,
	buildFileAttachmentBlock,
	buildAudioReplay,
	buildMusicCard,
	splitResourceCards,
	buildResourceCard
} from '/assets/core/message-view.js';
import { insertMention } from '/assets/core/mentions.js';
import { openHandle, resolveHtmlUrl } from '/assets/core/html-viewer.js';
import { attachSwipeQuote, attachDoubleClickCopy } from '/assets/core/message-gestures.js';
import { quotePreview } from '/assets/core/quotes.js';
import { openExternal, haptic } from './bridge.js';

/** 同一条发言人的消息在这个时间窗内合并头像与名称 */
const GROUP_WINDOW_MS = 5 * 60 * 1000;

const WEEKDAYS = ['日', '一', '二', '三', '四', '五', '六'];

function startOfDay(date) {
	return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
}

function dayKey(timestamp) {
	const date = new Date(timestamp || Date.now());
	if (Number.isNaN(date.getTime())) return 'unknown';
	return `${date.getFullYear()}-${date.getMonth() + 1}-${date.getDate()}`;
}

/** 日期分隔文案：今天 / 昨天 / 12月7日 周日 / 2025年12月7日 */
export function formatDateLabel(timestamp) {
	const date = new Date(timestamp || Date.now());
	if (Number.isNaN(date.getTime())) return '';
	const today = startOfDay(new Date());
	const target = startOfDay(date);
	const diffDays = Math.round((today - target) / 86400000);
	if (diffDays === 0) return '今天';
	if (diffDays === 1) return '昨天';
	const weekday = `周${WEEKDAYS[date.getDay()]}`;
	if (date.getFullYear() === new Date().getFullYear()) {
		return `${date.getMonth() + 1}月${date.getDate()}日 ${weekday}`;
	}
	return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日 ${weekday}`;
}

/** 气泡右上角的时间 */
export function formatClock(timestamp) {
	const date = new Date(timestamp || Date.now());
	if (Number.isNaN(date.getTime())) return '';
	return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' });
}

/** 搜索结果里的完整时间 */
export function formatFullTime(timestamp) {
	const date = new Date(timestamp || Date.now());
	if (Number.isNaN(date.getTime())) return '';
	const pad = value => String(value).padStart(2, '0');
	return `${date.getMonth() + 1}月${date.getDate()}日 ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/** 去掉群聊/用户前缀、人格自称前缀与思考块 */
function displayContent(message) {
	const parsed = parseSenderPrefix(message);
	return String(parsed.content || '')
		.replace(/<think>[\s\S]*?<\/think>/gi, '')
		.replace(/^\s+|\s+$/g, '');
}

function applyIdentityClass(element, kind) {
	if (kind === 'lunar') element.classList.add('lunar-message');
	else if (kind === 'crystal') element.classList.add('crystal-message');
	else if (kind === 'human') element.classList.add('human-message');
}

/** 判断一条记录是否为生活事件场景气泡 */
function isEventRecord(record) {
	if (!record) return false;
	if (record.role === 'event') return true;
	return Array.isArray(record.categories) && record.categories.includes('life_event');
}

export class MessageThread {
	/**
	 * @param {object} options
	 * @param {HTMLElement} options.listEl
	 * @param {string} [options.selfName]
	 * @param {(name:string)=>void} [options.onMention]
	 * @param {(audio:string)=>void} [options.onReplay]
	 * @param {(record:object, identity:object)=>void} [options.onQuote]
	 * @param {(record:object)=>void} [options.onCopy]
	 * @param {(record:object)=>void} [options.onRetry]
	 * @param {(id:string)=>void} [options.onJumpToQuote]
	 */
	constructor(options = {}) {
		this.listEl = options.listEl;
		this.selfName = options.selfName || '我';
		this.onMention = options.onMention || null;
		this.onReplay = options.onReplay || null;
		this.onQuote = options.onQuote || null;
		this.onCopy = options.onCopy || null;
		this.onRetry = options.onRetry || null;
		this.onJumpToQuote = options.onJumpToQuote || null;

		this.rendered = new Map();
		this.lastRecord = null;
		this.lastDay = '';
		this.emptyEl = null;
	}

	setSelfName(name) {
		this.selfName = name || '我';
	}

	/**
	 * 全量重建（历史翻页、搜索定位后的重排都走这里）
	 * @param {object[]} records
	 * @param {{animate?:boolean}} [options] 整表重排时关掉逐条入场动画，
	 *   否则一屏几十条会同时淡入，翻页像闪一下
	 */
	render(records = [], { animate = true } = {}) {
		this.listEl.innerHTML = '';
		this.rendered.clear();
		this.lastRecord = null;
		this.lastDay = '';
		this.emptyEl = null;
		if (!animate) {
			this.listEl.classList.add('is-restoring');
			requestAnimationFrame(() => this.listEl.classList.remove('is-restoring'));
		}

		if (!records.length) {
			this.showEmpty();
			return;
		}
		const fragment = document.createDocumentFragment();
		let previous = null;
		let previousDay = '';
		for (const record of records) {
			const day = dayKey(record.timestamp);
			if (day !== previousDay) {
				fragment.appendChild(this.buildDate(record.timestamp));
				previousDay = day;
			}
			const node = this.buildMessage(record, previous);
			fragment.appendChild(node);
			previous = record;
			if (record.id) this.rendered.set(record.id, node);
		}
		this.listEl.appendChild(fragment);
		this.lastRecord = previous;
		this.lastDay = previousDay;
	}

	/** 追加一条实时消息；同 id 就地替换 */
	append(record) {
		if (!record) return null;
		const existing = record.id ? this.rendered.get(record.id) : null;
		if (existing) {
			const replacement = this.buildMessage(record, this.previousOf(existing));
			existing.replaceWith(replacement);
			this.rendered.set(record.id, replacement);
			this.lastRecord = record;
			return replacement;
		}

		this.hideEmpty();
		const day = dayKey(record.timestamp);
		if (day !== this.lastDay) {
			this.listEl.appendChild(this.buildDate(record.timestamp));
			this.lastDay = day;
			this.lastRecord = null;
		}
		const node = this.buildMessage(record, this.lastRecord);
		this.listEl.appendChild(node);
		if (record.id) this.rendered.set(record.id, node);
		this.lastRecord = record;
		return node;
	}

	/** 找到节点前的上一条记录（用于替换时保持分组） */
	previousOf(element) {
		let node = element.previousElementSibling;
		while (node && !node.classList.contains('message')) node = node.previousElementSibling;
		if (!node) return null;
		const id = node.dataset.id;
		return this.recordIndex?.get(id) || null;
	}

	/** 记录索引由 History 注入，避免为分组再扫一遍 DOM */
	setRecordIndex(map) {
		this.recordIndex = map;
	}

	clear() {
		this.listEl.innerHTML = '';
		this.rendered.clear();
		this.lastRecord = null;
		this.lastDay = '';
		this.emptyEl = null;
	}

	showEmpty() {
		if (this.emptyEl) return;
		const empty = document.createElement('div');
		empty.className = 'thread-empty';
		empty.innerHTML = `
			<i class="fas fa-comment-dots"></i>
			<p>还没有消息</p>
			<small>说点什么，月华和琉璃都在这里</small>`;
		this.listEl.appendChild(empty);
		this.emptyEl = empty;
	}

	hideEmpty() {
		if (!this.emptyEl) return;
		this.emptyEl.remove();
		this.emptyEl = null;
	}

	buildDate(timestamp) {
		const wrap = document.createElement('div');
		wrap.className = 'thread-date';
		const chip = document.createElement('span');
		chip.textContent = formatDateLabel(timestamp);
		wrap.appendChild(chip);
		return wrap;
	}

	/** 是否带图片/视频：媒体消息与文本消息不合并，保证两者各自显示头像 */
	hasVisualMedia(record) {
		if (!record) return false;
		if (record.imageSrc || record.videoSrc) return true;
		return Array.isArray(record.attachments) && record.attachments.some(
			item => item && (item.type === 'image' || item.type === 'video')
		);
	}

	/** 是否与上一条属于同一组 */
	isGrouped(record, previous, identity) {
		if (!previous) return false;
		if (isEventRecord(record) || isEventRecord(previous)) return false;
		const previousIdentity = resolveMessageIdentity(previous, this.selfName);
		if (previousIdentity.name !== identity.name) return false;
		if (previousIdentity.kind !== identity.kind) return false;
		if (dayKey(previous.timestamp) !== dayKey(record.timestamp)) return false;
		const gap = (Number(record.timestamp) || 0) - (Number(previous.timestamp) || 0);
		if (gap < 0 || gap > GROUP_WINDOW_MS) return false;
		// 图片/视频与文本是两种阅读节奏：合并后第二条会隐藏头像和名称行，
		// 看起来像同一发送人只挂了一个头像。这里按媒体边界断开分组。
		if (this.hasVisualMedia(previous) || this.hasVisualMedia(record)) return false;
		const previousMusic = Array.isArray(previous.categories) && previous.categories.includes('music');
		const currentMusic = Array.isArray(record.categories) && record.categories.includes('music');
		return !previousMusic && !currentMusic;
	}

	/**
	 * 单条消息
	 * @param {object} record
	 * @param {object|null} previous
	 */
	buildMessage(record, previous) {
		if (isEventRecord(record)) return this.buildEventMessage(record);
		const identity = resolveMessageIdentity(record, this.selfName);
		const isSelf = identity.kind === 'self';
		const content = displayContent(record);
		const grouped = this.isGrouped(record, previous, identity);

		const item = document.createElement('div');
		item.className = `message ${isSelf ? 'user-message' : 'assistant-message'}`;
		applyIdentityClass(item, identity.kind);
		if (grouped) item.classList.add('is-grouped');
		if (record.id) item.dataset.id = record.id;
		item.dataset.role = record.role || '';
		item.dataset.timestamp = String(record.timestamp || '');

		// 头像：群成员可点名
		const avatar = document.createElement('img');
		avatar.className = 'msg-avatar';
		avatar.alt = identity.name;
		avatar.src = identity.avatar;
		avatar.loading = 'lazy';
		if (identity.kind === 'lunar' || identity.kind === 'crystal') {
			avatar.classList.add('is-mentionable');
			avatar.title = `点名 ${identity.name}`;
			const mention = () => {
				const input = document.getElementById('messageInput');
				if (input) insertMention(input, identity.name);
				this.onMention?.(identity.name);
			};
			avatar.addEventListener('click', mention);
			avatar.addEventListener('contextmenu', event => {
				event.preventDefault();
				mention();
			});
		}
		item.appendChild(avatar);

		const main = document.createElement('div');
		main.className = 'message-main';
		item.appendChild(main);

		// 名称行
		const header = document.createElement('div');
		header.className = 'message-header';
		const name = document.createElement('span');
		name.className = 'header-name';
		name.textContent = identity.name;
		header.appendChild(name);
		if (identity.sourceGroup) {
			const source = document.createElement('span');
			source.className = 'header-source';
			source.innerHTML = '<i class="fas fa-comments"></i>';
			source.appendChild(document.createTextNode(identity.sourceGroup));
			source.title = `来自 QQ 群聊：${identity.sourceGroup}`;
			header.appendChild(source);
		}
		const time = document.createElement('span');
		time.className = 'header-time';
		time.textContent = formatClock(record.timestamp);
		header.appendChild(time);
		main.appendChild(header);

		// 气泡
		const hasMusic = Array.isArray(record.categories) && record.categories.includes('music');

		const bubble = document.createElement('div');
		bubble.className = 'message-bubble';

		this.mountQuotes(bubble, record);

		// 正文里的网络句柄（@V / @U）抽出来，统一渲染为可点击网页卡片
		const parsed = splitResourceCards(content);
		if (parsed.text) {
			bubble.appendChild(buildTextBlock(parsed.text, {
				className: 'markdown-content',
				isPlain: isSelf,
				processThink: false
			}));
		} else if (!parsed.handles.length && hasMusic) {
			bubble.appendChild(buildTextBlock(`为你放一首《${record.musicTitle || '月华演奏曲'}》`, {
				className: 'markdown-content',
				isPlain: false,
				processThink: false
			}));
		}
		if (parsed.handles.length) {
			const list = document.createElement('div');
			list.className = 'resource-card-list';
			parsed.handles.forEach(handle => {
				list.appendChild(buildResourceCard(handle, { onOpen: url => openExternal(url), pending: !!record.pending }));
			});
			bubble.appendChild(list);
		}

		const media = this.buildMedia(record);
		if (media) bubble.appendChild(media);

		// 语音重播：音乐卡的音频属于演奏，不重复出胶囊
		if (record.audio && !hasMusic) {
			bubble.appendChild(buildAudioReplay({
				audio: record.audio,
				onReplay: audio => this.onReplay?.(audio)
			}));
		}

		if (bubble.childElementCount) main.appendChild(bubble);

		// 音乐卡
		if (hasMusic) {
			const card = buildMusicCard(record);
			if (card) main.appendChild(card);
		}

		// HTML 文档入口
		if (record.fileRef) this.mountDocRef(main, record);

		// 发送状态
		this.mountStatus(main, record);

		// 手势：双击气泡复制正文；右拖消息直接引用 / 取消引用
		attachDoubleClickCopy(bubble, () => this.onCopy?.(record), { haptic: () => haptic(6) });
		if (this.onQuote) {
			attachSwipeQuote(item, main, {
				onQuote: () => {
					haptic(10);
					this.onQuote(record, identity);
				}
			});
		}

		return item;
	}

	/** 生活事件场景气泡：居中虚线边框，无头像、无名称行，不参与左右布局与消息分组 */
	buildEventMessage(record) {
		const item = document.createElement('div');
		item.className = 'message event-message';
		if (record.id) item.dataset.id = record.id;
		item.dataset.role = 'event';
		item.dataset.timestamp = String(record.timestamp || '');

		const wrap = document.createElement('div');
		wrap.className = 'event-bubble-wrap';

		const bubble = document.createElement('div');
		bubble.className = 'event-bubble';

		const caption = document.createElement('div');
		caption.className = 'event-bubble-caption';
		caption.textContent = `生活片段 · ${formatClock(record.timestamp)}`;

		const body = document.createElement('div');
		body.className = 'event-bubble-content';
		body.textContent = String(record.content || '');

		bubble.append(caption, body);
		wrap.appendChild(bubble);
		item.appendChild(wrap);

		attachDoubleClickCopy(bubble, () => this.onCopy?.(record), { haptic: () => haptic(6) });
		return item;
	}

	/** 引用块：点按可跳回原消息 */
	mountQuotes(bubble, record) {
		const quotes = Array.isArray(record.quotes) ? record.quotes.filter(Boolean) : [];
		if (!quotes.length) return;
		const wrap = document.createElement('div');
		wrap.className = 'message-quote';
		const head = document.createElement('div');
		head.className = 'message-quote-header';
		head.innerHTML = `<i class="fas fa-quote-left"></i> 引用 ${quotes.length > 1 ? `${quotes.length} 条` : ''}`;
		wrap.appendChild(head);

		quotes.forEach(quote => {
			const row = document.createElement('button');
			row.type = 'button';
			row.className = 'message-quote-item';
			const sender = document.createElement('span');
			sender.className = 'message-quote-sender';
			sender.textContent = quote.sender || (quote.role === 'user' ? this.selfName : '月华');
			const text = document.createElement('span');
			text.className = 'message-quote-text';
			text.textContent = quotePreview(quote);
			row.appendChild(sender);
			row.appendChild(text);
			row.addEventListener('click', () => {
				const id = quote.id;
				if (id) this.onJumpToQuote?.(id);
			});
			wrap.appendChild(row);
		});
		bubble.appendChild(wrap);
	}

	/** 图片 / 视频 / 附件 / 语音转写 */
	buildMedia(record) {
		const wrap = document.createElement('div');
		wrap.className = 'message-media';

		if (record.imageSrc) {
			wrap.appendChild(buildImageBlock({
				src: record.imageSrc,
				label: record.imageLabel || '图片'
			}));
		}
		if (record.videoSrc) {
			wrap.appendChild(buildVideoBlock({ src: record.videoSrc }));
		}

		(record.attachments || []).forEach(attachment => {
			if (!attachment) return;
			if (attachment.type === 'image') {
				wrap.appendChild(buildImageBlock({
					src: attachment.src,
					label: attachment.label || '图片'
				}));
			} else if (attachment.type === 'video') {
				wrap.appendChild(buildVideoBlock({ src: attachment.src }));
			} else if (attachment.type === 'audio') {
				if (attachment.src) {
					wrap.appendChild(buildAudioBlock({ src: attachment.src, preload: 'metadata' }));
				} else {
					wrap.appendChild(buildVoiceTranscriptBlock(attachment));
				}
			} else if (attachment.type === 'file') {
				wrap.appendChild(buildFileAttachmentBlock(attachment));
			}
		});

		return wrap.childElementCount ? wrap : null;
	}

	/** 句柄指向 HTML 文档时，给出可点开的入口 */
	mountDocRef(container, record) {
		const ref = record.fileRef;
		if (!ref) return;
		resolveHtmlUrl(ref).then(doc => {
			if (!doc) return;
			const button = document.createElement('button');
			button.type = 'button';
			button.className = 'message-doc-ref';
			button.title = ref;
			const icon = document.createElement('i');
			icon.className = 'fas fa-file-code';
			const label = document.createElement('span');
			label.textContent = record.fileLabel || doc.title || ref;
			button.appendChild(icon);
			button.appendChild(label);
			button.addEventListener('click', () => {
				openHandle(ref, record.fileLabel || doc.title || '');
			});
			container.appendChild(button);
		});
	}

	/** 发送中 / 失败 + 重试 */
	mountStatus(container, record) {
		if (record.status !== 'sending' && record.status !== 'failed') return;
		const status = document.createElement('div');
		status.className = `message-status${record.status === 'failed' ? ' is-failed' : ''}`;
		status.dataset.statusFor = record.id || '';
		if (record.status === 'sending') {
			status.innerHTML = '<i class="fas fa-spinner fa-pulse"></i><span>发送中…</span>';
		} else {
			status.innerHTML = '<i class="fas fa-circle-exclamation"></i><span>发送失败</span>';
			const retry = document.createElement('button');
			retry.type = 'button';
			retry.className = 'message-retry';
			retry.textContent = '重试';
			retry.addEventListener('click', () => this.onRetry?.(record));
			status.appendChild(retry);
		}
		container.appendChild(status);
	}

	/** 更新发送状态；sent 时移除状态行 */
	updateStatus(id, status) {
		const item = this.rendered.get(id);
		if (item) {
			item.querySelector('.message-status')?.remove();
			item.classList.toggle('is-send-failed', status === 'failed');
		}
		const record = this.recordIndex?.get(id);
		if (record) record.status = status;
		if (status === 'sent' || !item || !record) return;
		this.mountStatus(item.querySelector('.message-main'), record);
	}

	find(id) {
		return this.rendered.get(id) || null;
	}

	/** 定位并高亮一条消息 */
	flash(id) {
		const element = this.find(id);
		if (!element) return false;
		element.scrollIntoView({ behavior: 'smooth', block: 'center' });
		element.classList.remove('is-flashing');
		requestAnimationFrame(() => element.classList.add('is-flashing'));
		setTimeout(() => element.classList.remove('is-flashing'), 1400);
		return true;
	}
}
