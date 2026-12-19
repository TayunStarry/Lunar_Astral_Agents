/**
 * 星月智能 · 安卓端 — 应用装配
 *
 * 单页结构：顶栏 / 消息流 / 输入区 + 附件、消息操作、搜索与设置层。
 * 消息渲染、音频队列、连续语音、用户称呼、头像与媒体信封全部来自
 * /assets/core 共享层；本文件只负责把它们接到安卓端的壳层上。
 */

import { WebSocketClient } from '/assets/core/socket.js';
import { AudioQueueManager } from '/assets/core/audio-queue.js';
import { VoiceChatManager } from '/assets/core/voice-chat.js';
import { ToastController } from '/assets/core/toast.js';
import { UserName, readUserName, saveUserName } from '/assets/core/username.js';
import { attachMentionMenu } from '/assets/core/mentions.js';
import { extractWebpageEnvelopes, audioEnvelope } from '/assets/core/media.js';
import * as Avatar from '/assets/core/avatar.js';
import { AgentStatusView } from '/assets/core/agent-status.js';
import { sendMessages } from './fetch.js';

import { LayerStack, watchTheme } from './ui.js';
import { computePopoverPosition } from './placement.js';
import { MessageThread } from './thread.js';
import { History } from './history.js';
import { Composer } from './composer.js';
import { SearchPage } from './search.js';
import { SettingsPage } from './settings.js';
import {
	isNative,
	invoke,
	haptic
} from './bridge.js';

const LIVE_ID_PREFIX = 'live-';

class AndroidApp {
	constructor() {
		this.toast = new ToastController({
			containerId: 'toastContainer',
			containerClass: 'toast-container',
			baseClass: 'toast-item',
			typeClassPrefix: 'toast-',
			showIcon: true,
			showClose: true,
			enterClass: 'toast-visible',
			leaveClass: 'toast-leaving'
		});
		this.toast.init();

		this.userName = new UserName();
		this.sending = false;
		this.socket = null;
		this.socketReady = false;
		this.actionRecord = null;
		// 顶栏运行状态（思考 / 绘画 / 搜索…）：连接状态由 settings.js 维护，这里只追加
		this.agentStatus = new AgentStatusView(document.getElementById('peerStatus'), { mode: 'append' });

		this.layers = new LayerStack({
			app: document.getElementById('app'),
			onChange: depth => {
				document.getElementById('app')?.classList.toggle('is-pushed', depth > 0 && this.layers.stack.some(id => this.layers.layers.get(id)?.kind === 'page'));
			}
		});

		this.thread = new MessageThread({
			listEl: document.getElementById('threadList'),
			selfName: '我',
			onReplay: audio => this.audioQueue.enqueue(audio),
			onAction: (record, element) => this.openActions(record, element),
			onQuote: (record, identity) => this.composer.addQuote(record, identity),
			onRetry: record => this.retry(record),
			onJumpToQuote: id => this.jumpTo(id),
			onMention: () => this.composer?.focus()
		});

		this.history = new History({
			scrollEl: document.getElementById('thread'),
			thread: this.thread,
			onStatus: text => this.setThreadHint(text),
			onLoadMore: (text, hasMore) => this.setLoadMore(text, hasMore),
			onAwayCount: count => this.setAwayCount(count)
		});

		this.composer = new Composer({
			onError: message => this.toast.error(message),
			onChange: () => this.updateJumpVisibility()
		});

		this.audioQueue = new AudioQueueManager({
			enhance: true,
			onIdle: () => this.voiceChat?.onAudioPlaybackChange()
		});

		this.voiceChat = new VoiceChatManager({
			audioQueue: this.audioQueue,
			onUtterance: payload => this.sendVoice(payload),
			onStatusChange: state => this.onVoiceState(state),
			onError: (type, reason) => this.onVoiceError(type, reason)
		});

		this.searchPage = new SearchPage({
			input: document.getElementById('searchInput'),
			list: document.getElementById('searchList'),
			meta: document.getElementById('searchMeta'),
			empty: document.getElementById('searchEmpty'),
			clearBtn: document.getElementById('searchClearBtn'),
			loadOlderBtn: document.getElementById('searchLoadOlder'),
			history: this.history,
			onSelect: id => this.selectSearchHit(id)
		});

		this.settingsPage = new SettingsPage({
			dot: document.getElementById('settingsDot'),
			statusText: document.getElementById('settingsStatusText'),
			origin: document.getElementById('settingsOrigin'),
			version: document.getElementById('settingsVersion'),
			onToast: message => this.toast.info(message)
		});
	}

	async boot() {
		watchTheme(document.querySelector('meta[name="theme-color"]'));
		await this.userName.init();
		await this.resolveIdentity();
		this.thread.setSelfName(this.userName.name);
		this.refreshIdentity();

		this.registerLayers();
		this.bindShell();
		this.bindComposer();
		this.bindThreadScroll();
		this.bindViewport();
		this.settingsPage.init();
		this.installBackHandler();

		await this.loadAvatars();
		this.connectSocket();
		await this.history.open();
		document.getElementById('threadSkeleton')?.setAttribute('hidden', '');
		document.getElementById('app')?.setAttribute('data-state', 'ready');
	}

	// ==== 身份 ====

	/**
	 * 读取原生已显式保存的称呼。
	 *
	 * UserConfig 的 get 会在未设置时回落到「子幽」，所以必须先问 hasUserName，
	 * 否则会用默认值覆盖网页里已经存在的称呼。
	 */
	readNativeName() {
		if (!isNative() || invoke('hasUserName') !== true) return '';
		const value = invoke('getUserName');
		return typeof value === 'string' ? value.trim() : '';
	}

	/**
	 * 统一称呼来源：原生 UserConfig（悬浮窗/旧界面设置过）优先，其次网页 storage。
	 *
	 * WebUI 直接使用共享的 UserName，默认值也是「子幽」；如果只读 storage，
	 * 用户在原生里设置的「猫猫」永远不会带进来，消息就会继续显示成子幽。
	 */
	async resolveIdentity() {
		const nativeName = this.readNativeName();
		const localName = readUserName();
		const name = nativeName || localName;
		if (!name) return;

		if (name !== this.userName.name) {
			this.userName.name = name;
			saveUserName(name);
		}
		this.syncNativeName(name);
	}

	syncNativeName(name) {
		if (!isNative() || !name) return;
		invoke('setUserName', name);
	}

	refreshIdentity() {
		const name = this.userName.name || '我';
		const button = document.getElementById('profileBtn');
		const avatar = document.getElementById('profileAvatar');
		if (button) {
			button.title = `${name} · 编辑称呼与头像`;
			button.setAttribute('aria-label', button.title);
		}
		Avatar.applyAvatarImage(avatar, 'user', name);
	}

	async loadAvatars() {
		try {
			await Avatar.loadAvatarMap();
		} catch {
			// 映射不可用时使用内嵌图标
		}
		this.refreshIdentity();
	}

	// ==== 层 ====

	registerLayers() {
		this.layers.register('attachSheet', { kind: 'sheet' });
		this.layers.register('actionSheet', {
			kind: 'action',
			onClose: () => this.clearActionRecord()
		});
		this.layers.register('cachePreview', {
			kind: 'action',
			onClose: () => {
				document.getElementById('cachePreviewBody')?.replaceChildren();
			}
		});
		this.layers.register('searchPage', {
			kind: 'page',
			onOpen: () => this.searchPage.open(),
			onClose: () => this.searchPage.close()
		});
		this.layers.register('settingsPage', { kind: 'page' });
		this.layers.register('connectionPage', {
			kind: 'page',
			onOpen: () => this.settingsPage.openConnection()
		});
		this.layers.register('cachePage', {
			kind: 'page',
			onOpen: () => this.settingsPage.openCache()
		});
		this.layers.register('permissionPage', {
			kind: 'page',
			onOpen: () => this.settingsPage.openPermissions()
		});
	}

	bindShell() {
		document.getElementById('profileBtn')?.addEventListener('click', () => this.openProfile());
		document.getElementById('searchBtn')?.addEventListener('click', () => this.openSearch());
		document.getElementById('settingsBtn')?.addEventListener('click', () => this.layers.open('settingsPage'));

		document.getElementById('loadMoreBtn')?.addEventListener('click', () => this.history.loadMore());
		document.getElementById('jumpLatest')?.addEventListener('click', () => {
			this.history.scrollToBottom(true);
		});

		// 设置页内的整页入口
		document.querySelectorAll('[data-open]').forEach(button => {
			button.addEventListener('click', () => {
				const page = button.dataset.open;
				if (page) this.layers.open(page);
			});
		});

		// 附件面板
		document.querySelectorAll('#attachSheet [data-accept]').forEach(tile => {
			tile.addEventListener('click', () => {
				this.layers.close('attachSheet');
				this.composer.pickFiles(tile.dataset.accept, tile.dataset.multiple === '1');
			});
		});

		// 消息操作取消后恢复气泡状态
		document.querySelectorAll('#actionSheet [data-close]').forEach(node => {
			node.addEventListener('click', () => this.clearActionRecord());
		});

		window.addEventListener('lunar:user-name-change', event => {
			const name = event.detail?.name;
			if (!name) return;
			this.userName.name = name;
			this.thread.setSelfName(name);
			this.syncNativeName(name);
			this.refreshIdentity();
		});
		window.addEventListener('lunar:avatar-change', () => this.refreshIdentity());
	}

	async openProfile() {
		await Avatar.openAvatarPicker({ name: this.userName.name });
		this.thread.setSelfName(this.userName.name);
		this.loadAvatars();
	}

	openSearch() {
		this.layers.open('searchPage');
	}

	selectSearchHit(id) {
		this.layers.close('searchPage');
		setTimeout(() => {
			if (!this.jumpTo(id)) this.toast.warning('这条消息已不在当前窗口');
		}, 260);
	}

	jumpTo(id) {
		const found = this.history.jumpTo(id);
		if (!found) return false;
		haptic(6);
		return true;
	}

	// ==== 输入区 ====

	bindComposer() {
		this.composer.setSendHandler(() => this.send());
		this.composer.setAttachHandler(() => this.layers.open('attachSheet'));
		this.composer.setVoiceStopHandler(() => this.toggleVoice());

		document.getElementById('voiceBtn')?.addEventListener('click', () => this.toggleVoice());

		const mentionMenu = document.getElementById('mentionMenu');
		if (mentionMenu) attachMentionMenu(this.composer.input, mentionMenu);
	}

	async toggleVoice() {
		const enabled = await this.voiceChat.toggle();
		this.toast[enabled ? 'success' : 'info'](enabled ? '连续语音已开启' : '连续语音已关闭', 2200);
		if (!enabled) this.composer.setVoiceState('idle');
	}

	onVoiceState(state) {
		this.composer.setVoiceState(state);
		if (state === 'idle') this.composer.setVoiceEnabled(false);
		else this.composer.setVoiceEnabled(true);
		invoke('setVoiceState', state);
	}

	onVoiceError(type, reason) {
		invoke('setVoiceState', 'error');
		if (type === 'not-allowed') this.toast.error('麦克风权限被拒绝，请在系统设置中允许');
		else if (type === 'unsupported') this.toast.warning(reason || '当前环境不支持连续语音');
		else if (type === 'send-failed') this.toast.error(reason || '语音发送失败');
	}

	async sendVoice({ file, base64Data }) {
		try {
			await sendMessages([{
				role: 'user',
				content: [
					{ type: 'text', text: this.userName.prefix() },
					audioEnvelope(file, base64Data, 'wav')
				]
			}]);
			invoke('setVoiceState', 'sent');
			return true;
		} catch (error) {
			this.toast.error(`语音发送失败：${error.message || error}`);
			return false;
		}
	}

	// ==== 发送 ====

	async send(snapshot, existingId = '') {
		if (this.sending) return;
		const data = snapshot || this.composer.snapshot();
		if (!data.text && !data.previews.length && !data.quotes.length) return;

		this.sending = true;
		this.composer.setSending(true);

		const clientId = existingId || `${LIVE_ID_PREFIX}${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
		const record = {
			id: clientId,
			role: 'user',
			sender: this.userName.name,
			categories: this.composer.optimisticCategories(data.text, data.previews),
			content: data.text,
			attachments: data.previews.length ? this.composer.buildOptimisticAttachments(data.previews) : undefined,
			quotes: data.quotes.length ? data.quotes : undefined,
			status: 'sending',
			timestamp: Date.now(),
			snapshot: data
		};
		this.history.appendLive(record);
		this.history.scrollToBottom(true);
		if (!existingId) this.composer.clearAfterSend();

		try {
			let envelopes = [];
			if (data.previews.length) {
				const results = await Promise.all(data.previews.map(preview => this.composer.fileManager.processFileUpload(preview)));
				envelopes = await this.composer.fileManager.buildFileContentBlocks(results);
			}

			const textSplit = await extractWebpageEnvelopes(data.text);
			envelopes.push(...textSplit.envelopes);

			const prefix = this.userName.prefix();
			const bodyText = textSplit.text ? prefix + textSplit.text : (envelopes.length || data.quotes.length ? prefix : '');
			const quoteBlock = data.quotes.length
				? { type: 'quote', quote: { messages: data.quotes } }
				: null;

			let content;
			if (envelopes.length || quoteBlock) {
				const blocks = [];
				if (quoteBlock) blocks.push(quoteBlock);
				if (bodyText) blocks.push({ type: 'text', text: bodyText });
				blocks.push(...envelopes);
				content = blocks;
			} else {
				content = bodyText;
			}

			const result = await sendMessages([{ id: clientId, role: 'user', content }]);
			this.applyAudioHandles(clientId, result?.handles);
			this.history.updateLiveStatus(clientId, 'sent');
		} catch (error) {
			console.error('[android] 发送失败', error);
			this.history.updateLiveStatus(clientId, 'failed');
			this.toast.error(`发送失败：${error.message || error}`);
		} finally {
			this.sending = false;
			this.composer.setSending(false);
			if (!isNative()) this.composer.focus();
		}
	}

	retry(record) {
		if (!record?.snapshot) {
			this.toast.warning('这条消息的附件已释放，请重新发送');
			return;
		}
		this.layers.close('actionSheet');
		this.send(record.snapshot, record.id);
	}

	applyAudioHandles(messageId, handles) {
		if (!messageId || !Array.isArray(handles) || !handles.length) return;
		const record = this.history.live.find(item => item?.id === messageId);
		if (!record?.attachments) return;
		let cursor = 0;
		record.attachments.forEach(attachment => {
			if (attachment?.type === 'audio' && cursor < handles.length) {
				if (handles[cursor]) attachment.handle = handles[cursor];
				cursor += 1;
			}
		});
	}

	// ==== 消息操作 ====

	openActions(record, element) {
		if (!record) return;
		this.actionRecord = record;
		const identity = Avatar.resolveMessageIdentity(record, this.userName.name);
		const preview = document.getElementById('actionPreview');
		const sender = document.getElementById('actionSender');
		if (sender) sender.textContent = identity.name;
		if (preview) preview.textContent = this.previewOf(record);

		const grid = document.getElementById('actionGrid');
		if (!grid) return;
		grid.innerHTML = '';

		const actions = [];
		actions.push({ icon: 'fa-copy', label: '复制', run: () => this.copy(record) });
		if (String(record.content || '').trim()) {
			actions.push({ icon: 'fa-i-cursor', label: '选择文本', run: () => this.selectText(record) });
		}
		actions.push({ icon: 'fa-quote-left', label: '引用', run: () => this.composer.addQuote(record, identity) });
		if (record.audio && !record.categories?.includes('music')) {
			actions.push({ icon: 'fa-play', label: '朗读', run: () => this.audioQueue.enqueue(record.audio) });
		}
		const image = record.imageSrc || record.attachments?.find(item => item?.type === 'image')?.src;
		if (image) {
			actions.push({
				icon: 'fa-up-right-and-down-left-from-center',
				label: '查看图片',
				run: () => window.previewImage?.(image, record.imageLabel || '图片')
			});
		}
		if (record.status === 'failed') {
			actions.push({ icon: 'fa-rotate-right', label: '重新发送', run: () => this.retry(record) });
		}

		actions.forEach(action => {
			const cell = document.createElement('button');
			cell.type = 'button';
			cell.className = 'action-cell';
			cell.innerHTML = `<i class="fas ${action.icon}"></i><span>${action.label}</span>`;
			cell.addEventListener('click', () => {
				this.layers.close('actionSheet');
				this.clearActionRecord();
				setTimeout(() => action.run(), 120);
			});
			grid.appendChild(cell);
		});

		// 有锚点就浮在气泡旁边，没有就回落到原来的底部面板
		const panel = document.getElementById('actionPanel');
		const layer = document.getElementById('actionSheet');
		panel?.classList.remove('is-placed');
		if (panel && element) {
			panel.classList.add('is-anchored');
			layer?.classList.add('is-popover');
			this.layers.open('actionSheet');
			requestAnimationFrame(() => this.placeActionPanel(panel, element));
			return;
		}
		panel?.classList.remove('is-anchored');
		layer?.classList.remove('is-popover');
		this.layers.open('actionSheet');
	}

	/**
	 * 浮层定位：优先贴在气泡上方，上方放不下就翻到下方。
	 * 水平方向按气泡的对齐边收口，小三角随后指向气泡中心附近。
	 * @param {HTMLElement} panel 浮层
	 * @param {HTMLElement} element 消息行
	 */
	placeActionPanel(panel, element) {
		const bubble = element.querySelector('.message-bubble') || element;
		const rect = bubble.getBoundingClientRect();
		const placement = computePopoverPosition({
			rect,
			width: panel.offsetWidth,
			height: panel.offsetHeight,
			viewportWidth: window.innerWidth,
			viewportHeight: window.innerHeight,
			align: element.classList.contains('user-message') ? 'end' : 'start'
		});

		panel.classList.toggle('is-below', placement.below);
		panel.style.left = `${placement.left}px`;
		panel.style.top = `${placement.top}px`;
		panel.style.setProperty('--pop-arrow-x', `${placement.arrowX}px`);
		panel.classList.add('is-placed');
	}

	clearActionRecord() {
		this.actionRecord = null;
		document.querySelectorAll('.message.is-pressing').forEach(node => node.classList.remove('is-pressing'));
		// 「选择文本」只对单条气泡临时放开选择；选区收起或换成别的气泡时撤掉
		const selection = window.getSelection();
		document.querySelectorAll('.message-bubble.is-selectable').forEach(node => {
			if (selection && !selection.isCollapsed && selection.containsNode(node, true)) return;
			node.classList.remove('is-selectable');
		});
	}

	previewOf(record) {
		const content = String(record.content || '').replace(/\s+/g, ' ').trim();
		if (content) {
			const runes = Array.from(content);
			return runes.length > 50 ? `${runes.slice(0, 50).join('')}…` : content;
		}
		const categories = record.categories || [];
		if (categories.includes('music')) return `[音乐] ${record.musicTitle || ''}`;
		if (categories.includes('image')) return '[图片]';
		if (categories.includes('video')) return '[视频]';
		if (categories.includes('voice')) return '[语音]';
		if (categories.includes('file')) return '[文件]';
		return '[消息]';
	}

	async copy(record) {
		const text = String(record.content || '').trim();
		if (!text) {
			this.toast.info('这条消息没有可复制的文本');
			return;
		}
		try {
			await navigator.clipboard.writeText(text);
			this.toast.success('已复制');
		} catch {
			const area = document.createElement('textarea');
			area.value = text;
			area.setAttribute('readonly', '');
			area.style.position = 'fixed';
			area.style.opacity = '0';
			document.body.appendChild(area);
			area.select();
			document.execCommand('copy');
			area.remove();
			this.toast.success('已复制');
		}
	}

	/**
	 * 为单条气泡临时放开文本选择并整段选中。
	 * 气泡默认 user-select:none（否则长按会和系统选区打架），
	 * 这里只在用户明确选择「选择文本」时解除，选区收起后自动恢复。
	 */
	selectText(record) {
		const item = record?.id ? this.thread.find(record.id) : null;
		const bubble = item?.querySelector('.message-bubble');
		if (!bubble) {
			this.toast.info('这条消息没有可选文本');
			return;
		}
		bubble.classList.add('is-selectable');
		const range = document.createRange();
		range.selectNodeContents(bubble);
		const selection = window.getSelection();
		if (!selection) return;
		selection.removeAllRanges();
		selection.addRange(range);

		const release = () => {
			const current = window.getSelection();
			if (current && !current.isCollapsed) return;
			bubble.classList.remove('is-selectable');
			document.removeEventListener('selectionchange', release);
		};
		document.addEventListener('selectionchange', release);
	}

	// ==== 滚动 ====

	bindThreadScroll() {
		const thread = document.getElementById('thread');
		thread?.addEventListener('scroll', () => {
			this.updateJumpVisibility();
			this.requestDateBadgeUpdate();
		}, { passive: true });

		// 历史翻页、实时消息与搜索定位都会重建/追加日期分隔，
		// 用 observer 统一刷新顶部日期胶囊，避免每个入口各自调用。
		const list = document.getElementById('threadList');
		if (list) {
			this.dateObserver?.disconnect();
			this.dateObserver = new MutationObserver(() => this.requestDateBadgeUpdate());
			this.dateObserver.observe(list, { childList: true });
		}
		this.requestDateBadgeUpdate();
		this.bindLoadMoreTrigger();
	}

	/**
	 * 翻页触发：盯住列表顶部的头部块，而不是每次滚动都算 scrollTop。
	 * 惯性滑动中不会反复重建列表；内容不足一屏时不自动翻页（改由按钮手动加载）。
	 */
	bindLoadMoreTrigger() {
		const head = document.getElementById('threadHead');
		const thread = this.history.scrollEl;
		if (!head || !thread) return;

		if ('IntersectionObserver' in window) {
			this.loadMoreObserver?.disconnect();
			this.loadMoreObserver = new IntersectionObserver(entries => {
				if (!entries.some(entry => entry.isIntersecting)) return;
				if (thread.scrollHeight <= thread.clientHeight + 1) return;
				this.history.loadMore();
			}, { root: thread, rootMargin: '140px 0px 0px 0px' });
			this.loadMoreObserver.observe(head);
			return;
		}

		// 老 WebView 兜底：直接看滚动位置
		thread.addEventListener('scroll', () => {
			if (thread.scrollHeight <= thread.clientHeight + 1) return;
			if (thread.scrollTop <= 56) this.history.loadMore();
		}, { passive: true });
	}

	/**
	 * 键盘弹起时把消息流钉回底部。
	 * visualViewport 变化发生在布局重排之前，用它判断「弹键盘前是否贴底」，
	 * 否则用户永远停在半截消息上。
	 */
	bindViewport() {
		const viewport = window.visualViewport;
		if (!viewport) return;
		const pin = () => {
			if (!this.history.stickToBottom) return;
			requestAnimationFrame(() => this.history.scrollToBottom(false));
			clearTimeout(this.viewportPinTimer);
			// 键盘动画分多帧，动画结束后再补一次
			this.viewportPinTimer = setTimeout(() => {
				if (this.history.stickToBottom) this.history.scrollToBottom(false);
			}, 260);
		};
		viewport.addEventListener('resize', pin);
		viewport.addEventListener('scroll', pin);
	}

	requestDateBadgeUpdate() {
		if (this.dateBadgeFrame) return;
		this.dateBadgeFrame = requestAnimationFrame(() => {
			this.dateBadgeFrame = 0;
			this.updateDateBadge();
		});
	}

	/**
	 * 顶部只保留一个当前日期。
	 *
	 * 日期分隔本身随消息流滚动；当某个分隔完全滚出顶部后，
	 * 才用固定的浮层胶囊接替它。否则多个 sticky 分隔会同时贴在顶部叠在一起。
	 */
	updateDateBadge() {
		const thread = document.getElementById('thread');
		const badge = document.getElementById('threadDateBadge');
		const label = badge?.firstElementChild;
		if (!thread || !badge || !label) return;

		const headers = [...document.querySelectorAll('#threadList > .thread-date')];
		if (!headers.length) {
			badge.hidden = true;
			return;
		}

		const top = thread.getBoundingClientRect().top;
		let current = null;
		for (const header of headers) {
			if (header.getBoundingClientRect().top <= top + 1) current = header;
			else break;
		}

		// 当前日期胶囊还在可视区顶部时，不重复显示浮层。
		if (!current || current.getBoundingClientRect().bottom > top + 1) {
			badge.hidden = true;
			return;
		}

		const text = current.textContent.trim();
		if (!text) {
			badge.hidden = true;
			return;
		}
		label.textContent = text;
		badge.hidden = false;
	}

	updateJumpVisibility() {
		const button = document.getElementById('jumpLatest');
		if (!button) return;
		const away = !this.history.isNearBottom() && this.history.scrollEl.scrollTop > 120;
		button.hidden = !away;
	}

	setAwayCount(count) {
		const badge = document.getElementById('jumpCount');
		if (!badge) return;
		badge.textContent = count > 99 ? '99+' : String(count);
		badge.hidden = count <= 0;
		if (count > 0) {
			const button = document.getElementById('jumpLatest');
			if (button) button.hidden = false;
		}
	}

	setThreadHint(text) {
		const hint = document.getElementById('threadHint');
		if (hint) hint.textContent = text || '';
	}

	setLoadMore(text, hasMore) {
		const button = document.getElementById('loadMoreBtn');
		const hint = document.getElementById('threadHint');
		if (button) {
			button.hidden = !hasMore;
			const span = button.querySelector('span');
			if (span) span.textContent = hasMore ? '加载更早的消息' : '';
		}
		if (hint && text) hint.textContent = text;
	}

	// ==== WebSocket ====

	connectSocket() {
		const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
		const client = new WebSocketClient(`${protocol}//${window.location.host}/ws?channel=message-terminal`, {
			maxReconnectAttempts: 8,
			getReconnectDelay: attempt => Math.min(1000 * attempt, 6000),
			onStatus: status => this.onSocketStatus(status)
		});
		client.onMessage(message => this.handleSocketMessage(message));
		// 连接状态由顶部横幅统一表达；重连期间反复弹 Toast 会遮住界面
		client.connect();
		this.socket = client;
	}

	onSocketStatus(status) {
		this.settingsPage.updateConnection(status);
		// 断线后不再有状态点送达，先收回顶栏的「思考中」，避免停在最后一帧
		if (status === 'closed' || status === 'failed' || status === 'reconnecting') this.agentStatus?.reset();
		const banner = document.getElementById('netBanner');
		const text = document.getElementById('netBannerText');
		const connected = status === 'open';
		if (banner) banner.hidden = connected;
		if (text) {
			if (status === 'reconnecting') text.textContent = '连接断开，正在重连…';
			else if (status === 'failed') text.textContent = '连接失败，请检查服务器设置';
			else if (status === 'closed') text.textContent = '连接已关闭';
			else if (status === 'connecting') text.textContent = '正在连接服务器…';
		}
		// 断线期间到达的回复不会重发：重连成功后补拉一遍增量，
		// 否则这些消息要等下一次整页刷新才会出现。
		if (!connected) return;
		const refresh = () => this.history.refresh().catch(error => {
			console.warn('[android] 重连补拉失败', error);
		});
		if (!this.socketReady) {
			this.socketReady = true;
			// 首连晚于首屏加载时，补一次增量，避免两者之间的消息空档
			if (this.history.records) refresh();
			return;
		}
		refresh();
	}

	async handleSocketMessage(message) {
		switch (message.type) {
			case 'context':
				await this.handleContext(message.data || {});
				break;
			case 'image':
				this.handleImage(message.data || {});
				break;
			case 'user_message':
				this.handleUserMessage(message.data || {});
				break;
			case 'error':
				this.voiceChat.notifyAssistantReply({ hasAudio: false });
				this.toast.error(message.data?.content || '发生错误');
				break;
			case 'engine': {
				const engine = message.data || {};
				if (engine.type === 'agent_status' && engine.payload?.state) {
					const state = engine.payload.state;
					// 顶栏连接状态由 settings.js 维护，运行状态只在其后追加一段
					this.agentStatus?.set(state);
					invoke('setAgentState', state);
				}
				break;
			}
			default:
				break;
		}
	}

	handleImage(data) {
		const images = data.images || [];
		const label = data.sticker ? '表情包' : '图片';
		images.forEach((image, index) => {
			const url = (image.startsWith('data:') || image.startsWith('http') || image.startsWith('/'))
				? image
				: `/file/read/${image.replace(/^\.?\//, '')}`;
			this.history.appendLive({
				id: Array.isArray(data.ids) ? data.ids[index] || undefined : undefined,
				role: 'assistant',
				categories: ['image'],
				content: '',
				sender: data.sender || '',
				imageSrc: url,
				imageLabel: label,
				timestamp: Date.now()
			});
			window.previewImage?.(url, label);
		});
	}

	handleUserMessage(data) {
		if (!data.id) return;
		this.history.appendLive({
			id: data.id,
			role: 'user',
			sender: data.sender || '',
			categories: Array.isArray(data.categories) && data.categories.length ? data.categories : ['text'],
			content: data.content || '',
			attachments: data.attachments,
			quotes: data.quotes,
			timestamp: Number(data.timestamp) || Date.now(),
			status: 'sent'
		});
	}

	async handleContext(data) {
		const subType = data.type || 'text';
		const content = data.content || '';
		const audio = data.audio || '';
		const voiceActive = this.voiceChat.enabled;

		if (!data.auto) {
			this.voiceChat.notifyAssistantReply({
				hasAudio: voiceActive && subType !== 'music' && !!audio,
				autoPlay: voiceActive
			});
		}

		if (subType === 'music') {
			this.history.appendLive({
				id: data.id || undefined,
				role: 'assistant',
				categories: ['music'],
				content: '',
				audio,
				sender: data.sender || '',
				musicTitle: data.title || '',
				musicSummary: data.summary || '',
				musicDuration: Number(data.duration) || 0,
				musicLyrics: Array.isArray(data.lyrics) ? data.lyrics : [],
				mvUrl: data.mvUrl || '',
				mvHandle: data.mvHandle || '',
				mvPath: data.mvPath || '',
				timestamp: Date.now()
			});
			return;
		}

		if (content) {
			this.history.appendLive({
				id: data.id || undefined,
				role: 'assistant',
				categories: audio ? ['text', 'voice'] : ['text'],
				content,
				audio,
				sender: data.sender || '',
				biliUrl: data.biliUrl || '',
				biliTitle: data.biliTitle || '',
				timestamp: Date.now()
			});
		}
		if (audio && voiceActive) {
			this.audioQueue.enqueue(audio);
			this.voiceChat.onAudioPlaybackChange();
		}
	}

	// ==== 返回键 ====

	installBackHandler() {
		window.__lunarBack = () => {
			if (this.layers.closeTop()) return true;
			if (this.history.scrollEl && !this.history.isNearBottom()) {
				this.history.scrollToBottom(true);
				return true;
			}
			if (this.voiceChat.enabled) {
				this.voiceChat.disable();
				return true;
			}
			return false;
		};
	}
}

document.addEventListener('DOMContentLoaded', () => {
	const app = new AndroidApp();
	window.lunarAndroidApp = app;
	app.boot().catch(error => {
		console.error('[android] 启动失败', error);
		document.getElementById('threadSkeleton')?.setAttribute('hidden', '');
		app.toast.error('页面初始化失败，请重新加载');
	});
});
