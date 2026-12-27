/**
 * 星月智能 · 安卓端 — 历史记录与增量
 *
 * 数据接口与访客端一致：/chat/history?since=&limit= 拿增量，
 * ?before=&limit= 拿更早的一页。页面内只保留内存记录，不落盘。
 *
 * 与访客端的差别：
 *   - 渲染交给 MessageThread（日期分隔、同发言人合并、右拖引用 / 双击复制）；
 *   - 向上翻页真正请求服务端，并用「首条可见消息」锚定滚动位置，
 *     避免整表重建后阅读位置跳动；
 *   - 为服务端未带 id 的历史记录补一个稳定 id，供搜索定位与引用跳转使用；
 *   - 乐观发送产生的 blob 地址在本文件统一回收。
 */

const HISTORY_ENDPOINT = '/chat/history';
const FETCH_LIMIT = 48;
const PAGE_SIZE = 20;
const MAX_RECORDS = 600;
const MAX_LIVE = 50;
const REFRESH_INTERVAL = 15000;
/** 同一内容在时间窗内视为同一条消息（实时推送与历史增量共用口径） */
const DEDUP_WINDOW_MS = 120000;

function recordKey(item) {
	if (!item) return '';
	return [
		item.role || '',
		item.sender || '',
		String(item.content || ''),
		String(item.audio || item.imageSrc || item.videoSrc || '')
	].join('\u0000');
}

/** 稳定短哈希：只用于给历史记录补 id，不参与业务 */
function hashCode(text) {
	let hash = 5381;
	for (let index = 0; index < text.length; index += 1) {
		hash = ((hash << 5) + hash) ^ text.charCodeAt(index);
	}
	return (hash >>> 0).toString(36);
}

function isBlobUrl(value) {
	return typeof value === 'string' && value.startsWith('blob:');
}

export class History {
	/**
	 * @param {object} options
	 * @param {HTMLElement} options.scrollEl
	 * @param {import('./thread.js').MessageThread} options.thread
	 * @param {(text:string)=>void} [options.onStatus]
	 * @param {(text:string, visible:boolean)=>void} [options.onLoadMore]
	 * @param {(count:number)=>void} [options.onAwayCount]
	 */
	constructor(options = {}) {
		this.scrollEl = options.scrollEl;
		this.thread = options.thread;
		this.onStatus = options.onStatus || null;
		this.onLoadMore = options.onLoadMore || null;
		this.onAwayCount = options.onAwayCount || null;

		this.records = null;
		this.live = [];
		this.serverCursor = 0;
		this.loading = false;
		this.loadingOlder = false;
		this.opening = false;
		this.hasOlder = true;
		this.loadError = false;
		this.loadedAt = 0;
		this.awayCount = 0;
		/** 是否跟随到底部：键盘弹起、实时消息到达时据此决定要不要钉底 */
		this.stickToBottom = true;
		/** 乐观发送产生的 blob 地址，仅在不再被任何记录引用时回收 */
		this.blobs = new Set();

		this.scrollEl?.addEventListener('scroll', () => this.onScroll(), { passive: true });
		window.addEventListener('pagehide', () => this.disposeBlobs());
	}

	// ==== 数据 ====

	async fetchHistory(since = 0, before = 0) {
		const query = new URLSearchParams();
		if (before > 0) query.set('before', String(before));
		else query.set('since', String(since || 0));
		query.set('limit', String(FETCH_LIMIT));
		try {
			const response = await fetch(`${HISTORY_ENDPOINT}?${query.toString()}`, {
				credentials: 'same-origin',
				cache: 'no-store'
			});
			if (!response.ok) throw new Error(`HTTP ${response.status}`);
			const data = await response.json();
			const messages = Array.isArray(data.messages)
				? data.messages.filter(item => item && typeof item === 'object')
				: [];
			return { messages, latest: Number(data.latest) || 0 };
		} catch {
			return null;
		}
	}

	/** 服务端记录可能没有 id：补一个基于内容的稳定 id */
	ensureId(record) {
		if (!record) return record;
		if (!record.id) {
			record.id = `hist-${Number(record.timestamp) || 0}-${hashCode(recordKey(record))}`;
		}
		return record;
	}

	oldestTimestamp() {
		return Number(this.records?.[0]?.timestamp) || 0;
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

	/** 是否已有同内容的实时消息渲染在界面上（服务端记录可能带不同 id） */
	hasRenderedLiveCopy(record) {
		return this.live.some(item => item
			&& this.sameContent(item, record)
			&& this.thread.find(item.id));
	}

	/**
	 * 合并一批记录（增量与向前翻页共用）：按 id/内容去重后重排。
	 * @returns {number} 新增条数
	 */
	mergeRecords(batch) {
		if (!Array.isArray(batch) || !batch.length) return 0;
		if (!this.records) this.records = [];
		let added = 0;
		for (const item of batch) {
			this.ensureId(item);
			const key = recordKey(item);
			const timestamp = Number(item.timestamp) || 0;
			const existing = this.records.findIndex(record => record && (
				(item.id && record.id === item.id)
				|| (key && recordKey(record) === key
					&& Math.abs((Number(record.timestamp) || 0) - timestamp) <= DEDUP_WINDOW_MS)
			));
			if (existing >= 0) {
				this.records[existing] = Object.assign({}, this.records[existing], item);
			} else {
				this.records.push(item);
				added += 1;
			}
		}
		if (!added) return 0;
		this.records.sort((left, right) => (Number(left.timestamp) || 0) - (Number(right.timestamp) || 0));
		this.trimRecords();
		return added;
	}

	/** 记录上限；丢弃的是最早的一批，服务端仍可再取，因此重新允许向前翻页 */
	trimRecords() {
		if (!this.records || this.records.length <= MAX_RECORDS) return;
		this.records = this.records.slice(this.records.length - MAX_RECORDS);
		this.hasOlder = true;
		this.sweepBlobs();
	}

	async load() {
		this.onStatus?.('加载中…');
		const since = this.serverCursor;
		let changed = 0;
		let page = await this.fetchHistory(since);
		if (page && !page.messages.length && since > 0 && page.latest > 0 && page.latest < since) {
			// 服务端记录被清空或回退：从头重新对齐
			this.serverCursor = 0;
			page = await this.fetchHistory(0);
		}
		if (page) {
			if (page.latest > 0) this.serverCursor = page.latest;
			changed = this.mergeRecords(page.messages);
			this.loadError = false;
			// 首屏就不足一页，说明已经是全部历史，不必再显示「加载更早」
			if (since === 0 && page.messages.length < FETCH_LIMIT) this.hasOlder = false;
			this.onStatus?.('');
		} else {
			this.loadError = true;
			this.onStatus?.('历史记录读取失败');
		}
		this.loadedAt = Date.now();
		this.syncIndex();
		return changed;
	}

	/**
	 * 向上取一页更早的记录
	 * @returns {Promise<number>} -1 网络失败；0 没有更早的记录；>0 新增条数
	 */
	async loadOlder() {
		const oldest = this.oldestTimestamp();
		if (!oldest) {
			this.hasOlder = false;
			return 0;
		}
		const page = await this.fetchHistory(0, oldest);
		if (!page) return -1;
		if (!page.messages.length) {
			this.hasOlder = false;
			return 0;
		}
		const added = this.mergeRecords(page.messages);
		// 内存上限把刚取到的更早记录又裁掉了（极端长会话）：到此为止，
		// 否则每次滚到顶部都会再请求同一页。
		if (!added || this.oldestTimestamp() >= oldest) {
			this.hasOlder = false;
			return 0;
		}
		if (page.messages.length < FETCH_LIMIT) this.hasOlder = false;
		this.syncIndex();
		return added;
	}

	/** 首次进入：加载并显示最新一页 */
	async open() {
		// 连接建立与首屏加载可能同时触发，避免两次并发拉取
		if (this.opening) return;
		if (this.records) {
			if (Date.now() - this.loadedAt > REFRESH_INTERVAL) await this.refresh();
			return;
		}
		this.opening = true;
		try {
			await this.load();
			if (this.loadError) {
				this.onStatus?.('历史记录读取失败，下拉可重试');
				this.thread.render([]);
				return;
			}
			if (!this.records?.length) this.onStatus?.('还没有历史记录');
			this.renderLatest();
		} finally {
			this.opening = false;
		}
	}

	/**
	 * 重连或回到前台时补拉：只追加缺失的尾部消息，不重建整表。
	 * @returns {Promise<boolean>} 是否有新记录
	 */
	async refresh() {
		if (!this.records) {
			await this.open();
			return false;
		}
		const stick = this.isNearBottom();
		const changed = await this.load();
		if (!changed) {
			this.updateFooter();
			return false;
		}
		const all = this.allRecords();
		const last = this.thread.lastRecord;
		const startIndex = last?.id ? all.findIndex(record => record?.id === last.id) : -1;
		const fresh = (startIndex >= 0 ? all.slice(startIndex + 1) : all.slice(-PAGE_SIZE))
			.filter(record => record?.id
				&& !this.thread.find(record.id)
				&& !this.hasRenderedLiveCopy(record));
		fresh.forEach(record => this.thread.append(record));
		if (fresh.length) {
			if (stick) requestAnimationFrame(() => this.scrollToBottom(true));
			else {
				const unread = fresh.filter(record => record.role === 'assistant' || record.role === 'user').length;
				if (unread > 0) {
					this.awayCount += unread;
					this.onAwayCount?.(this.awayCount);
				}
			}
		}
		this.updateFooter();
		return true;
	}

	/** 服务端记录 + 尚未落盘的实时记录 */
	allRecords() {
		if (!this.records) return this.live.slice();
		const server = this.records;
		const lastTimestamp = server.length ? Number(server[server.length - 1].timestamp) || 0 : 0;
		const consumed = new Set();
		let cursor = server.length - 1;
		for (let index = this.live.length - 1; index >= 0 && cursor >= 0; index -= 1) {
			const item = this.live[index];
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

	/** 供线程替换消息时查上一条 */
	syncIndex() {
		const map = new Map();
		this.allRecords().forEach(record => {
			if (record?.id) map.set(record.id, record);
		});
		this.thread.setRecordIndex(map);
	}

	// ==== blob 回收 ====

	blobUrlsOf(record) {
		const urls = [];
		if (!record) return urls;
		if (isBlobUrl(record.imageSrc)) urls.push(record.imageSrc);
		(record.attachments || []).forEach(attachment => {
			if (isBlobUrl(attachment?.src)) urls.push(attachment.src);
		});
		return urls;
	}

	trackBlobs(record) {
		this.blobUrlsOf(record).forEach(url => this.blobs.add(url));
	}

	/** 回收已不被任何记录引用的 blob 地址 */
	sweepBlobs() {
		if (!this.blobs.size) return;
		const inUse = new Set();
		this.allRecords().forEach(record => {
			this.blobUrlsOf(record).forEach(url => inUse.add(url));
		});
		for (const url of [...this.blobs]) {
			if (inUse.has(url)) continue;
			URL.revokeObjectURL(url);
			this.blobs.delete(url);
		}
	}

	disposeBlobs() {
		for (const url of this.blobs) URL.revokeObjectURL(url);
		this.blobs.clear();
	}

	// ==== 渲染 ====

	renderLatest() {
		this.syncIndex();
		this.thread.render(this.allRecords(), { animate: false });
		this.updateFooter();
		requestAnimationFrame(() => this.scrollToBottom(false));
		this.resetAway();
	}

	/** 重排前记录首条可见消息的位置，重排后原样还原 */
	captureAnchor() {
		const node = this.thread.listEl?.querySelector('.message');
		if (!node) return null;
		return { id: node.dataset.id || '', top: node.getBoundingClientRect().top };
	}

	restoreAnchor(anchor) {
		if (!anchor) return;
		const node = (anchor.id && this.thread.find(anchor.id))
			|| this.thread.listEl?.querySelector('.message');
		if (!node) return;
		const delta = node.getBoundingClientRect().top - anchor.top;
		if (delta) this.scrollEl.scrollTop += delta;
	}

	/**
	 * 向上加载一页：先向服务端补齐更早的记录，再整表重排并锚定阅读位置。
	 * 一次性重排而不是逐页拼接，是为了让日期分隔与同发言人分组在页边界处也正确。
	 */
	async loadMore() {
		if (this.loadingOlder) return;
		// 首屏还没拿到记录时，任何翻页触发都直接忽略：
		// 否则会把「没有记录」误判成「没有更早的记录」，永久关掉翻页
		if (!this.records?.length) {
			this.updateFooter();
			return;
		}
		if (!this.hasOlder) {
			this.updateFooter();
			return;
		}
		const anchor = this.captureAnchor();
		this.loadingOlder = true;
		this.onStatus?.('正在加载更早的消息…');
		const added = await this.loadOlder();
		this.loadingOlder = false;
		this.onStatus?.(added < 0 ? '更早的消息加载失败，滑到顶部可重试' : '');
		if (added > 0) {
			this.syncIndex();
			this.thread.render(this.allRecords(), { animate: false });
			this.restoreAnchor(anchor);
		}
		this.updateFooter();
	}

	updateFooter() {
		if (this.loadingOlder) {
			this.onLoadMore?.('正在加载更早的消息…', true);
			return;
		}
		const hasMore = this.hasOlder && this.allRecords().length > 0;
		this.onLoadMore?.(hasMore ? '上滑加载更早的消息' : '没有更早的消息了', hasMore);
	}

	onScroll() {
		// 记录「弹键盘/尺寸变化前是否贴底」，键盘钉底与实时消息跟随都读这个值
		this.stickToBottom = this.isNearBottom();
		if (this.stickToBottom) this.resetAway();
	}

	isNearBottom() {
		if (!this.scrollEl) return true;
		const distance = this.scrollEl.scrollHeight - this.scrollEl.scrollTop - this.scrollEl.clientHeight;
		return distance < 72;
	}

	scrollToBottom(smooth = true) {
		this.scrollEl.scrollTo({
			top: this.scrollEl.scrollHeight,
			behavior: smooth ? 'smooth' : 'auto'
		});
		this.stickToBottom = true;
		this.resetAway();
	}

	resetAway() {
		if (!this.awayCount) return;
		this.awayCount = 0;
		this.onAwayCount?.(0);
	}

	// ==== 实时 ====

	/**
	 * 实时消息：先进入内存，再决定是否跟随到底部。
	 * @param {object} record
	 * @returns {object} 带 id 的记录
	 */
	appendLive(record) {
		if (!record) return null;
		const hasStableId = Boolean(record.id);
		this.ensureId(record);
		this.trackBlobs(record);
		const stick = this.isNearBottom();
		this.stickToBottom = stick;

		const existing = this.live.findIndex(item => item && item.id === record.id);
		if (existing >= 0) {
			this.live[existing] = Object.assign({}, this.live[existing], record);
			this.syncIndex();
			this.thread.append(this.live[existing]);
			this.sweepBlobs();
			return this.live[existing];
		}

		// 没有稳定 id 的推送（如助手 context）按内容兜底去重：
		// 同一条消息被重复推送、或服务端历史已先一步落库渲染时不再追加第二份。
		const duplicate = this.live.findIndex(item => item
			&& item.id !== record.id
			&& this.sameContent(item, record)
			&& this.thread.find(item.id)
			&& (!hasStableId || item.id.startsWith('hist-')));
		if (duplicate >= 0) {
			const merged = Object.assign(
				{}, this.live[duplicate], record, { id: this.live[duplicate].id }
			);
			this.live[duplicate] = merged;
			this.syncIndex();
			this.thread.append(merged);
			this.sweepBlobs();
			return merged;
		}
		if (!hasStableId && this.records) {
			const known = this.records.find(item => item && this.sameContent(item, record));
			if (known) {
				this.sweepBlobs();
				return known;
			}
		}

		this.live.push(record);
		if (this.live.length > MAX_LIVE) this.live.splice(0, this.live.length - MAX_LIVE);
		if (!this.records) {
			this.sweepBlobs();
			return record;
		}

		const lastTimestamp = this.records.length
			? Number(this.records[this.records.length - 1].timestamp) || 0
			: 0;
		if ((Number(record.timestamp) || 0) <= lastTimestamp && !record.id?.startsWith('live-')) {
			this.sweepBlobs();
			return record;
		}

		this.syncIndex();
		this.thread.append(record);
		if (stick) {
			requestAnimationFrame(() => this.scrollToBottom(true));
		} else if (record.role === 'assistant' || record.role === 'user') {
			this.awayCount += 1;
			this.onAwayCount?.(this.awayCount);
		}
		this.sweepBlobs();
		return record;
	}

	updateLiveStatus(id, status) {
		if (!id) return;
		const record = this.live.find(item => item && item.id === id);
		if (record) record.status = status;
		const merged = this.records?.find(item => item && item.id === id);
		if (merged) merged.status = status;
		this.syncIndex();
		this.thread.updateStatus(id, status);
		if (status === 'failed') requestAnimationFrame(() => this.scrollToBottom(true));
	}

	// ==== 搜索与定位 ====

	/**
	 * 在已加载记录中检索
	 * @param {string} query
	 * @returns {Array<{record:object, text:string, index:number}>}
	 */
	search(query) {
		const keyword = String(query || '').trim();
		if (!keyword) return [];
		const lower = keyword.toLowerCase();
		const results = [];
		const records = this.allRecords();
		for (let index = records.length - 1; index >= 0; index -= 1) {
			const record = records[index];
			const text = this.searchText(record);
			const at = text.toLowerCase().indexOf(lower);
			if (at < 0) continue;
			results.push({ record, text, index: at });
			if (results.length >= 80) break;
		}
		return results;
	}

	/** 当前可搜索的消息条数（搜索范围提示用） */
	searchScope() {
		return this.allRecords().length;
	}

	/** 可搜索文本：正文 + 语音转写 + 文件名 */
	searchText(record) {
		const parts = [];
		const content = String(record.content || '')
			.replace(/^\s*(?:\[群聊[:：][^\]]*\])?\s*\[用户[:：][^\]]*\]\s*[:：]\s*/, '')
			.replace(/^\s*(?:\[月华\]|月华|\[琉璃\]|琉璃)\s*[:：]\s*/, '')
			.replace(/<think>[\s\S]*?<\/think>/gi, '');
		if (content) parts.push(content);
		(record.attachments || []).forEach(attachment => {
			if (attachment?.text) parts.push(String(attachment.text));
			if (attachment?.label) parts.push(String(attachment.label));
		});
		if (record.musicTitle) parts.push(String(record.musicTitle));
		return parts.join(' ').trim();
	}

	/** 定位消息：不在渲染窗口时先补渲染再高亮 */
	jumpTo(id) {
		if (!id) return false;
		if (!this.thread.find(id)) {
			const records = this.allRecords();
			if (!records.some(record => record?.id === id)) return false;
			this.syncIndex();
			this.thread.render(records, { animate: false });
			this.updateFooter();
		}
		return this.thread.flash(id);
	}
}
