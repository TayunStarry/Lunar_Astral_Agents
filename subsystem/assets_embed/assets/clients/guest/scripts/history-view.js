/**
 * 访客端历史记录视图
 *
 * 数据来源：/chat/history?since=&limit= 服务端游标增量；访客端不做本地持久化缓存，
 * 页面内只保留内存中的最新记录。实时记录由 WebSocket 追加。
 * 渲染只做访客端必要的展示层，媒体与播放能力复用共享组件：
 * - 内容块：/assets/core/message-view.js（图片 / 视频 / 音频 / 语音 / 文件 / 音乐卡）
 * - 消息手势：/assets/core/message-gestures.js（右拖引用 / 双击复制）
 * - 音乐卡：window.LunarMusicPlayer（/assets/music_player）
 * - 图片预览：window.previewImage（multimedia_preview）
 * - 语音重播：AudioQueue（./tts.js，仅用户点击触发）
 */

import { AudioQueue } from './tts.js';
import { getUserName } from './username.js';
import { resolveMessageIdentity, parseSenderPrefix } from '/assets/core/avatar.js';
import { insertMention } from '/assets/core/mentions.js';
import { openHandle, resolveHtmlUrl } from '/assets/core/html-viewer.js';
import { attachSwipeQuote, attachDoubleClickCopy } from '/assets/core/message-gestures.js';
import { quotePreview } from '/assets/core/quotes.js';
import {
	buildTextBlock,
	buildImageBlock,
	buildVideoBlock,
	buildAudioBlock,
	buildVoiceTranscriptBlock,
	buildAudioReplay,
	buildMusicCard,
	buildFileAttachmentBlock,
	splitResourceCards,
	buildResourceCard
} from '/assets/core/message-view.js';

// 增量历史接口；limit 与服务端聊天缓存保留量一致
const HISTORY_ENDPOINT = '/chat/history';
const HISTORY_LIMIT = 48;
// 首屏条数
const PAGE_SIZE = 20;
// 单次会话最多渲染的历史条数：与服务端保留量对齐
const MAX_RENDER = 48;
// 距顶部多远开始加载更早的消息
const LOAD_MORE_THRESHOLD = 48;
// 同一内容在时间窗内视为同一条消息（实时推送与历史增量共用口径）
const DEDUP_WINDOW_MS = 120000;

/** 去掉群聊/用户前缀、助手自称前缀与思考块，只保留可展示正文 */
function stripContentPrefixes(text, role) {
	return String(parseSenderPrefix({ content: text, role }).content || '')
		.replace(/<think>[\s\S]*?<\/think>/gi, '')
		.trim();
}

/** 群聊身份：月华 / 琉璃 / 我 / QQ 外部用户 */
function resolveIdentity(msg) {
	const identity = resolveMessageIdentity(msg, getUserName());
	// 共享解析只返回身份信息，正文需单独剥离前缀（含「琉璃：」这类正文自称）与思考块
	identity.content = stripContentPrefixes(msg.content, msg.role);
	return identity;
}

function formatTime(timestamp) {
	if (!timestamp) return '';
	const date = new Date(timestamp);
	if (Number.isNaN(date.getTime())) return '';
	return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' });
}

/** 消息去重键：角色 + 发送者 + 正文 + 媒体地址 */
function recordKey(item) {
	if (!item) return '';
	return [
		item.role || '',
		item.sender || '',
		String(item.content || ''),
		String(item.audio || item.imageSrc || item.videoSrc || '')
	].join('\u0000');
}

export class HistoryView {
	constructor({ scrollEl, listEl, statusEl, isQuoted, onQuote, onCopy, onJumpToQuote }) {
		this.scrollEl = scrollEl;
		this.listEl = listEl;
		this.statusEl = statusEl;
		/** 判断某条消息当前是否已加入引用（由页面维护引用态） */
		this.isQuoted = isQuoted || null;
		/** 右拖引用回调：(record, identity) => void */
		this.onQuote = onQuote || null;
		/** 双击复制回调：(record) => void */
		this.onCopy = onCopy || null;
		/** 点击引用块定位被引用消息：(id) => void */
		this.onJumpToQuote = onJumpToQuote || null;
		/** @type {Array<object>|null} 原始记录（时间正序） */
		this.records = null;
		/** 会话内服务端游标（仅内存，不落盘） */
		this.serverCursor = 0;
		/** 实时推送到达、可能尚未写入历史文件的消息 */
		this.live = [];
		/** 下一次向前加载的结束下标（不含） */
		this.pointer = 0;
		/** 允许向前加载到的下界（MAX_RENDER 保护） */
		this.floor = 0;
		this.loading = false;
		this.loadError = false;
		this.loadedAt = 0;
		this.rafPending = false;
		this.scrollEl?.addEventListener('scroll', () => this.scheduleScrollCheck(), { passive: true });
	}

	/** 同一发言内容且时间相近：用于实时消息与服务端记录的兜底去重 */
	sameContent(left, right) {
		if (!left || !right) return false;
		const key = recordKey(left);
		if (!key || recordKey(right) !== key) return false;
		return Math.abs(
			(Number(left.timestamp) || 0) - (Number(right.timestamp) || 0)
		) <= DEDUP_WINDOW_MS;
	}

	/** 实时消息是否已渲染在列表里 */
	isRendered(id) {
		return Boolean(id && this.listEl?.querySelector(`.history-item[data-id="${id}"]`));
	}

	/** 是否已有同内容的实时消息渲染在界面上（服务端记录可能带不同 id） */
	hasRenderedLiveCopy(record) {
		return this.live.some(item => item
			&& this.sameContent(item, record)
			&& this.isRendered(item.id));
	}

	/** 进入历史视图：首次加载并渲染最新一页，之后仅在数据过期时静默刷新 */
	async open() {
		if (!this.records) {
			await this.load();
			if (this.loadError) {
				this.setStatus('历史记录读取失败');
				return;
			}
			this.renderLatest();
			return;
		}
		if (Date.now() - this.loadedAt > 15000) {
			const nearBottom = this.isNearBottom();
			const changed = await this.load();
			if (this.loadError) this.setStatus('历史记录读取失败');
			else if (changed && nearBottom) this.renderLatest();
			else this.updateStatus();
		}
	}

	/** 按服务端游标读取增量记录（仅内存合并，不做本地持久化） */
	async fetchHistory(since) {
		try {
			const res = await fetch(`${HISTORY_ENDPOINT}?since=${since}&limit=${HISTORY_LIMIT}`,
				{ credentials: 'same-origin', cache: 'no-store' });
			if (!res.ok) throw new Error('HTTP ' + res.status);
			const data = await res.json();
			const messages = Array.isArray(data.messages)
				? data.messages.filter(item => item && typeof item === 'object')
				: [];
			return { messages, latest: Number(data.latest) || 0 };
		} catch {
			return null;
		}
	}

	/** 把服务端增量并入内存记录，返回是否有实际新增。 */
	mergeHistory(batch) {
		if (!Array.isArray(batch) || !batch.length) return false;
		if (!this.records) this.records = [];
		let changed = false;
		for (const item of batch) {
			const key = recordKey(item);
			const timestamp = Number(item.timestamp) || 0;
			const existing = this.records.findIndex(record => record && (
				(item.id && record.id === item.id)
				|| (key && recordKey(record) === key
					&& Math.abs((Number(record.timestamp) || 0) - timestamp) <= DEDUP_WINDOW_MS)
			));
			if (existing >= 0) {
				// 游标边界上的同一条消息会重复返回，替换但不算新增
				this.records[existing] = Object.assign({}, this.records[existing], item);
			} else {
				this.records.push(item);
				changed = true;
			}
		}
		if (!changed) return false;
		this.records.sort((left, right) => (Number(left.timestamp) || 0) - (Number(right.timestamp) || 0));
		if (this.records.length > HISTORY_LIMIT) {
			this.records = this.records.slice(-HISTORY_LIMIT);
		}
		return true;
	}

	async load() {
		this.setStatus('加载中…');
		const since = this.serverCursor;
		let changed = false;
		let page = await this.fetchHistory(since);
		if (page && !page.messages.length && since > 0 && page.latest > 0 && page.latest < since) {
			// 服务端记录被重置或时钟回退：清空游标补拉一次最新记录
			this.serverCursor = 0;
			page = await this.fetchHistory(0);
		}
		if (page) {
			if (page.latest > 0) this.serverCursor = page.latest;
			if (!this.records) this.records = [];
			changed = this.mergeHistory(page.messages);
			this.loadError = false;
		} else {
			this.loadError = true;
		}
		this.loadedAt = Date.now();
		return changed;
	}

	/**
	 * 服务端记录 + 尚未落盘的实时记录
	 *
	 * 后端写入历史时不回传消息 ID，而实时记录的时间戳取客户端接收时刻（总略晚于落盘时刻），
	 * 只按时间比较会把刚写入的同一条消息再渲染一次。这里改为从尾部按「内容 + 相近时间」
	 * 与服务端记录逐条对齐，已落盘的实时记录不再重复展示。
	 */
	allRecords() {
		if (!this.records) return this.live.slice();
		const server = this.records;
		const lastTimestamp = server.length ? Number(server[server.length - 1].timestamp) || 0 : 0;
		const consumed = new Set();
		let cursor = server.length - 1;
		for (let index = this.live.length - 1; index >= 0 && cursor >= 0; index -= 1) {
			const item = this.live[index];
			// 从服务端记录尾部往前找同一条消息：内容一致且时间相差不超过 2 分钟
			for (let probe = cursor; probe >= 0; probe -= 1) {
				const record = server[probe];
				if (!this.sameContent(record, item)) continue;
				consumed.add(index);
				cursor = probe - 1;
				break;
			}
		}
		const pending = this.live.filter((item, index) => {
			if (consumed.has(index)) return false;
			return (Number(item.timestamp) || 0) > lastTimestamp;
		});
		return server.concat(pending);
	}

	/**
	 * 实时消息到达：先进入列表，再交给调用方播报。
	 * 这里不依赖任何音频事件；历史视图未打开时只留在内存，打开时随首屏渲染。
	 * 用户消息可携带 status（sending / failed / sent），用于乐观渲染的发送状态标记。
	 */
	appendLive(record) {
		if (!record) return;
		const hasStableId = Boolean(record.id);
		if (!record.id) record.id = `live-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
		// 同一 id 的正式记录到达时就地替换本地临时气泡，避免同一条消息出现两次
		const existingIndex = this.live.findIndex(item => item && item.id === record.id);
		if (existingIndex >= 0) {
			this.live[existingIndex] = record;
			const oldItem = this.listEl?.querySelector(`.history-item[data-id="${record.id}"]`);
			if (oldItem) oldItem.replaceWith(this.buildItem(record));
			return;
		}
		// 没有稳定 id 的推送（如助手 context）按内容兜底去重：
		// 同一条消息被重复推送、或服务端历史已先一步落库渲染时不再追加第二份。
		const duplicate = this.live.findIndex(item => item
			&& item.id !== record.id
			&& this.sameContent(item, record)
			&& this.isRendered(item.id)
			&& (!hasStableId || item.id.startsWith('live-')));
		if (duplicate >= 0) {
			const merged = Object.assign(
				{}, this.live[duplicate], record, { id: this.live[duplicate].id }
			);
			this.live[duplicate] = merged;
			const oldItem = this.listEl?.querySelector(`.history-item[data-id="${merged.id}"]`);
			if (oldItem) oldItem.replaceWith(this.buildItem(merged));
			return;
		}
		if (!hasStableId && this.records) {
			const known = this.records.find(item => item && this.sameContent(item, record));
			if (known) return;
		}
		this.live.push(record);
		// 长驻页面兜底：实时记录只保留最近 50 条，避免 base64 音频长期驻留内存
		if (this.live.length > 50) this.live.splice(0, this.live.length - 50);
		if (!this.records || !this.listEl) return;
		const lastTimestamp = this.records.length
			? Number(this.records[this.records.length - 1].timestamp) || 0
			: 0;
		// 已被服务端记录覆盖的消息，重新加载时会再次出现，这里不重复追加
		if ((Number(record.timestamp) || 0) <= lastTimestamp) return;
		const stickToBottom = this.isNearBottom();
		this.listEl.appendChild(this.buildItem(record));
		if (stickToBottom) this.scrollEl.scrollTop = this.scrollEl.scrollHeight;
	}

	/**
	 * 更新实时消息的发送状态（乐观渲染：发送中 → 已发送 / 失败）
	 *
	 * 只改状态行，不整条重绘：失败时保留用户已输入的内容与附件预览，
	 * 输入框内容也由调用方保留，用户可直接重试。
	 *
	 * @param {string} id - appendLive 返回记录上的 id
	 * @param {'sending'|'failed'|'sent'} status - 目标状态
	 */
	updateLiveStatus(id, status) {
		if (!id) return;
		const record = this.live.find(item => item && item.id === id);
		if (!record) return;
		record.status = status;
		const item = this.listEl?.querySelector(`.history-item[data-id="${id}"]`);
		if (!item) return;
		let line = item.querySelector('.history-send-status');
		if (status === 'sent') {
			line?.remove();
			item.classList.remove('is-send-failed');
			return;
		}
		if (!line) {
			line = document.createElement('div');
			line.className = 'history-send-status';
			item.appendChild(line);
		}
		line.textContent = status === 'failed' ? '发送失败' : '发送中…';
		item.classList.toggle('is-send-failed', status === 'failed');
		if (status === 'failed') {
			// 失败状态尽量让用户一眼看到（用户消息气泡在列表底部）
			this.scrollEl && (this.scrollEl.scrollTop = this.scrollEl.scrollHeight);
		}
	}

	/** 渲染最新一页，并滚到底部 */
	renderLatest() {
		if (!this.listEl) return;
		this.listEl.innerHTML = '';
		const all = this.allRecords();
		const total = all.length;
		this.floor = Math.max(0, total - MAX_RENDER);
		this.pointer = Math.max(this.floor, total - PAGE_SIZE);
		if (total === 0) {
			this.setStatus('还没有历史记录');
			return;
		}
		const fragment = document.createDocumentFragment();
		for (let index = this.pointer; index < total; index++) {
			fragment.appendChild(this.buildItem(all[index]));
		}
		this.listEl.appendChild(fragment);
		this.updateStatus();
		requestAnimationFrame(() => {
			this.scrollEl.scrollTop = this.scrollEl.scrollHeight;
		});
	}

	/** 向前追加更早的一页，保持当前阅读位置不跳动 */
	loadMore() {
		if (this.loading || !this.listEl || this.pointer <= this.floor) return;
		this.loading = true;
		this.setStatus('加载中…');
		const start = Math.max(this.floor, this.pointer - PAGE_SIZE);
		const all = this.allRecords();
		const fragment = document.createDocumentFragment();
		for (let index = start; index < this.pointer; index++) {
			fragment.appendChild(this.buildItem(all[index]));
		}
		const previousHeight = this.scrollEl.scrollHeight;
		this.listEl.prepend(fragment);
		this.pointer = start;
		// 追加后补偿滚动距离，避免视口跳到顶部
		this.scrollEl.scrollTop += this.scrollEl.scrollHeight - previousHeight;
		this.loading = false;
		this.updateStatus();
	}

	scheduleScrollCheck() {
		if (this.rafPending) return;
		this.rafPending = true;
		requestAnimationFrame(() => {
			this.rafPending = false;
			if (this.scrollEl.scrollTop <= LOAD_MORE_THRESHOLD) this.loadMore();
		});
	}

	isNearBottom() {
		if (!this.scrollEl) return true;
		const distance = this.scrollEl.scrollHeight - this.scrollEl.scrollTop - this.scrollEl.clientHeight;
		return distance < 32;
	}

	updateStatus() {
		if (this.pointer > this.floor) this.setStatus('上滑加载更早的消息');
		else this.setStatus('没有更早的消息了');
	}

	setStatus(text) {
		if (this.statusEl) this.statusEl.textContent = text || '';
	}

	/** 生活事件场景气泡：居中虚线边框，无头像、无发送者 */
	buildEventItem(msg) {
		const item = document.createElement('div');
		item.className = 'history-item is-event';
		if (msg.id) item.dataset.id = msg.id;
		const bubble = document.createElement('div');
		bubble.className = 'history-event-bubble';
		const caption = document.createElement('div');
		caption.className = 'history-event-caption';
		caption.textContent = `生活片段 · ${formatTime(msg.timestamp)}`;
		const content = document.createElement('div');
		content.className = 'history-event-content';
		content.textContent = msg.content || '';
		bubble.append(caption, content);
		if (content.textContent) {
			attachDoubleClickCopy(bubble, () => this.onCopy?.(msg));
		}
		item.appendChild(bubble);
		return item;
	}

	/** 单条记录：头像 + 发送者 + 来源群聊 + 时间 + 气泡（正文 / 媒体 / 语音） */
	buildItem(msg) {
		if (msg.role === 'event' || (Array.isArray(msg.categories) && msg.categories.includes('life_event'))) {
			return this.buildEventItem(msg);
		}
		const role = msg.role === 'user' ? 'user' : 'assistant';
		const identity = resolveIdentity(msg);
		const isSelf = identity.kind === 'self';
		const item = document.createElement('div');
		item.className = `history-item ${isSelf ? 'is-user' : 'is-assistant'}`;
		if (identity.kind === 'lunar') item.classList.add('is-lunar');
		if (identity.kind === 'human') item.classList.add('is-human');
		if (identity.kind === 'crystal') item.classList.add('is-crystal');
		if (msg.id) item.dataset.id = msg.id;
		if (msg.id && this.isQuoted?.(msg.id)) item.classList.add('quote-selected');
		if (msg.status === 'sending' || msg.status === 'failed') {
			item.classList.add('is-send-pending');
			if (msg.status === 'failed') item.classList.add('is-send-failed');
		}

		const avatar = document.createElement('img');
		avatar.className = 'history-avatar';
		avatar.alt = identity.name;
		avatar.src = identity.avatar;
		// 群成员头像：点击或长按直接把「@月华 / @琉璃」写进输入框
		if (identity.kind === 'lunar' || identity.kind === 'crystal') {
			avatar.classList.add('is-mentionable');
			avatar.title = `点击或长按点名 ${identity.name}`;
			const mention = () => insertMention(document.getElementById('messageInput'), identity.name);
			avatar.addEventListener('click', mention);
			avatar.addEventListener('contextmenu', event => {
				event.preventDefault();
				mention();
			});
		}
		item.appendChild(avatar);

		const body = document.createElement('div');
		body.className = 'history-body';
		item.appendChild(body);

		const meta = document.createElement('div');
		meta.className = 'history-meta';
		const sender = document.createElement('span');
		sender.className = 'history-sender';
		sender.textContent = identity.name;
		meta.appendChild(sender);
		if (identity.sourceGroup) {
			const source = document.createElement('span');
			source.className = 'history-source';
			source.innerHTML = '<i class="fas fa-comments"></i>';
			source.appendChild(document.createTextNode(identity.sourceGroup));
			source.title = `来自 QQ 群聊：${identity.sourceGroup}`;
			meta.appendChild(source);
		}
		const time = document.createElement('span');
		time.className = 'history-time';
		time.textContent = formatTime(msg.timestamp);
		meta.appendChild(time);
		body.appendChild(meta);

		const hasMusic = Array.isArray(msg.categories) && msg.categories.includes('music');
		// 正文里的网络句柄（@V / @U）抽出来，统一渲染为可点击网页卡片
		const parsed = splitResourceCards(identity.content || '');

		const bubble = document.createElement('div');
		bubble.className = 'history-bubble';
		this.mountQuotes(bubble, msg);
		if (parsed.text) bubble.appendChild(this.buildText(parsed.text, isSelf ? 'user' : 'assistant'));
		else if (!parsed.handles.length && hasMusic) bubble.appendChild(this.buildText(`为你放一首《${msg.musicTitle || '月华演奏曲'}》`, 'assistant'));
		if (parsed.handles.length) {
			const list = document.createElement('div');
			list.className = 'resource-card-list';
			parsed.handles.forEach(handle => list.appendChild(buildResourceCard(handle, { pending: !!msg.pending })));
			bubble.appendChild(list);
		}

		const media = this.buildMedia(msg);
		if (media) bubble.appendChild(media);

		// 语音重播：音乐消息的 audio 属于演奏音频，已由音乐卡承载
		if (msg.audio && !hasMusic) {
			bubble.appendChild(buildAudioReplay({
				audio: msg.audio,
				onReplay: (audio) => AudioQueue.enqueue(audio)
			}));
		}

		// 消息手势：右拖引用；双击气泡复制正文
		attachSwipeQuote(item, body, {
			onQuote: () => this.onQuote?.(msg, identity)
		});
		if (bubble.childElementCount) {
			attachDoubleClickCopy(bubble, () => this.onCopy?.(msg));
		}

		if (bubble.childElementCount) body.appendChild(bubble);

		if (hasMusic && window.LunarMusicPlayer) {
			const card = buildMusicCard(msg);
			if (card) body.appendChild(card);
		}

		// 聊天记录里的 HTML 文档引用：句柄指向 .html/.htm 时渲染可点开的入口
		if (msg.fileRef) this.mountHtmlDocRef(body, msg);

		// 乐观渲染的发送状态（发送中 / 发送失败）
		if (msg.status === 'sending' || msg.status === 'failed') {
			const status = document.createElement('div');
			status.className = 'history-send-status';
			status.textContent = msg.status === 'failed' ? '发送失败' : '发送中…';
			body.appendChild(status);
		}
		return item;
	}

	buildText(raw, role) {
		// 用户原文按纯文本展示；助手正文复用共享 Markdown 渲染
		return buildTextBlock(raw, {
			className: 'history-text',
			isPlain: role === 'user',
			processThink: false
		});
	}

	/** 气泡内的引用块（点击条目定位到被引用的消息） */
	mountQuotes(bubble, msg) {
		const quotes = Array.isArray(msg.quotes) ? msg.quotes.filter(Boolean) : [];
		if (!quotes.length) return;
		const wrap = document.createElement('div');
		wrap.className = 'message-quote';
		const head = document.createElement('div');
		head.className = 'message-quote-header';
		head.innerHTML = `<i class="fas fa-quote-left"></i> 引用${quotes.length > 1 ? ` ${quotes.length} 条` : ''}`;
		wrap.appendChild(head);
		const selfName = getUserName();
		quotes.forEach(quote => {
			const row = document.createElement('div');
			row.className = 'message-quote-item';
			const sender = document.createElement('span');
			sender.className = 'message-quote-sender';
			sender.textContent = quote.sender || (quote.role === 'user' ? selfName : '月华');
			const text = document.createElement('span');
			text.className = 'message-quote-text';
			text.textContent = quotePreview(quote);
			row.append(sender, text);
			if (quote.id) {
				row.title = '点击定位到被引用的消息';
				row.addEventListener('click', () => this.onJumpToQuote?.(quote.id));
			}
			wrap.appendChild(row);
		});
		bubble.appendChild(wrap);
	}

	/** 同步消息行上的引用选中态 */
	syncQuoteSelection() {
		if (!this.listEl) return;
		this.listEl.querySelectorAll('.history-item').forEach(item => {
			const id = item.dataset.id;
			item.classList.toggle('quote-selected', Boolean(id && this.isQuoted?.(id)));
		});
	}

	/** 滚动到指定消息并闪烁提示；找不到返回 false */
	flashMessage(id) {
		if (!id || !this.listEl) return false;
		const escaped = window.CSS?.escape ? CSS.escape(id) : String(id).replace(/"/g, '\\"');
		const item = this.listEl.querySelector(`.history-item[data-id="${escaped}"]`);
		if (!item) return false;
		item.scrollIntoView({ behavior: 'smooth', block: 'center' });
		item.classList.remove('is-flashing');
		requestAnimationFrame(() => item.classList.add('is-flashing'));
		setTimeout(() => item.classList.remove('is-flashing'), 1400);
		return true;
	}

	/**
	 * 资源引用入口：句柄指向 HTML 文档时用内嵌查看器打开
	 *
	 * 访客端气泡内引用块只展示消息摘要，非 HTML 文档保持不展示（与原行为一致）；
	 * 句柄 → 地址解析复用 /assets/core/html-viewer.js，不新增后端接口。
	 */
	mountHtmlDocRef(container, msg) {
		const ref = msg.fileRef;
		if (!ref) return;
		resolveHtmlUrl(ref).then(doc => {
			if (!doc) return;
			const btn = document.createElement('button');
			btn.type = 'button';
			btn.className = 'history-file-ref';
			btn.title = ref;
			const icon = document.createElement('i');
			icon.className = 'fas fa-file-code';
			const name = document.createElement('span');
			name.className = 'history-file-ref-name';
			name.textContent = msg.fileLabel || doc.title || ref;
			btn.appendChild(icon);
			btn.appendChild(name);
			btn.addEventListener('click', () => {
				openHandle(ref, msg.fileLabel || doc.title || '');
			});
			container.appendChild(btn);
		});
	}

	/** 图片 / 视频 / 附件块（内容块由共享层构建，这里只保留访客端媒体容器） */
	buildMedia(msg) {
		const wrap = document.createElement('div');
		wrap.className = 'history-media';
		if (msg.imageSrc) wrap.appendChild(buildImageBlock({ src: msg.imageSrc, label: msg.imageLabel || '图片' }));
		if (msg.videoSrc) wrap.appendChild(buildVideoBlock({ src: msg.videoSrc }));
		(msg.attachments || []).forEach(att => {
			if (!att) return;
			if (att.type === 'image') wrap.appendChild(buildImageBlock({ src: att.src, label: att.label || '图片' }));
			else if (att.type === 'video') wrap.appendChild(buildVideoBlock({ src: att.src }));
			else if (att.type === 'audio') {
				if (att.src) wrap.appendChild(buildAudioBlock({ src: att.src, preload: 'metadata' }));
				else wrap.appendChild(buildVoiceTranscriptBlock(att));
			}
			else if (att.type === 'file') wrap.appendChild(buildFileAttachmentBlock(att));
		});
		return wrap.childElementCount ? wrap : null;
	}
}
