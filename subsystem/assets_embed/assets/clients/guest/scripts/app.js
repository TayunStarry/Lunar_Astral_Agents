import { WebSocketClient } from '/assets/core/socket.js';
import { VoiceChat } from './voice.js';
import { Toast } from './toast.js';
import { sendMessages } from './fetch.js';
import { initUserName, getUserNamePrefix, getUserName } from './username.js';
import { FilePreviewManager } from './file-manager.js';
import { HistoryView } from './history-view.js';
import { applyBackground } from '/assets/core/background.js';
import { extractWebpageEnvelopes } from '/assets/core/media.js';
import { formatFileSize } from './file.js';
import * as Avatar from '/assets/core/avatar.js';
import { attachMentionMenu } from '/assets/core/mentions.js';
import { AgentStatusView } from '/assets/core/agent-status.js';
import { copyToClipboard } from '/assets/core/utils.js';
import { MAX_QUOTED_MESSAGES, quoteSnapshotOf, quotePreview } from '/assets/core/quotes.js';
import { copyableMessageText } from '/assets/core/message-gestures.js';

class LunarCoreApp {
	wsClient = null;
	isLoading = false;
	messageInput = null;
	sendButton = null;
	errorToast = null;
	voiceBtn = null;
	fileImportBtn = null;
	fileInput = null;
	fileManager = null;
	historyView = null;
	userName = '我';
	/** 上一次语音状态：用于识别「用户主动关闭语音」并通知安卓悬浮窗 */
	lastVoiceState = 'idle';
	/** 顶栏运行状态视图：待机时还原「3 人 · 成员」 */
	agentStatus = null;
	/** 待发送引用快照（右拖消息加入 / 取消） */
	quotes = [];
	quoteTray = null;
	quoteTrayList = null;
	quoteClearBtn = null;

	constructor() {
		// 确保称呼可用：读取本浏览器存储（桌面布局与移动布局共用一份）
		initUserName().then(name => {
			this.userName = name || '我';
			this.refreshMyAvatar();
		});
		this.initElements();
		this.initAgentStatus();
		this.initAndroidMenu();
		this.initAvatar();
		this.initMentions();
		applyBackground();
		this.initVoiceChat();
		this.initEventListeners();
		this.initHistoryView();
		this.initWebSocket();
	}

	initElements() {
		this.messageInput = document.getElementById('messageInput');
		this.sendButton = document.getElementById('sendButton');
		this.errorToast = document.getElementById('errorToast');
		this.voiceBtn = document.getElementById('voiceBtn');
		this.fileImportBtn = document.getElementById('fileImportBtn');
		this.fileInput = document.getElementById('fileInput');
		this.quoteTray = document.getElementById('quoteTray');
		this.quoteTrayList = document.getElementById('quoteTrayList');
		this.quoteClearBtn = document.getElementById('quoteClearBtn');

		// 附件管理器：气泡预览区 + 错误提示 + 按钮状态联动
		this.fileManager = new FilePreviewManager(
			document.getElementById('filePreviewArea'),
			(msg) => this.showError(msg),
			() => this.updateActionButton()
		);
	}

	/**
	 * 顶栏运行状态：把「星月智能」当前在做什么（思考 / 绘画 / 搜索…）
	 * 写进状态行；状态由智能体自己上报，不从消息内容反推。
	 */
	initAgentStatus() {
		const host = document.getElementById('headStatus');
		if (!host) return;
		this.agentStatus = new AgentStatusView(host);
	}

	/**
	 * 安卓返回键菜单：用页面内弹层承载，和主界面共用同一套
	 * 玻璃面板、圆角与强调色，替代系统默认的白色对话框。
	 */
	initAndroidMenu() {
		if (!window.LunarAndroid) return;
		this.androidMenu = null;
		window.__lunarMenuState = () => (this.androidMenu ? 'open' : 'available');
		window.__lunarOpenMenu = () => this.openAndroidMenu();
		window.__lunarCloseMenu = () => this.closeAndroidMenu();
	}

	openAndroidMenu() {
		if (this.androidMenu) return;
		const items = [
			{ action: 'settings', icon: 'fa-server', label: '服务器设置' },
			{ action: 'permission', icon: 'fa-microphone', label: '语音权限设置' },
			{ action: 'floating', icon: 'fa-window-restore', label: '进入悬浮窗' },
			{ action: 'reload', icon: 'fa-rotate-right', label: '重新加载页面' },
			{ action: 'exit', icon: 'fa-right-from-bracket', label: '退出应用', danger: true }
		];
		const mask = document.createElement('div');
		mask.className = 'qq-modal-mask';
		mask.innerHTML = `
			<div class="qq-modal m-menu" role="dialog" aria-label="星月智能菜单">
				<header class="qq-modal-head">
					<div class="m-menu-head">
						<div class="m-menu-logo"><i class="fas fa-moon"></i></div>
						<div class="m-menu-head-text">
							<b>星月智能</b>
							<span>局域网 · 月华与琉璃</span>
						</div>
					</div>
					<button class="qq-iconbtn" type="button" data-close title="关闭">
						<i class="fas fa-xmark"></i>
					</button>
				</header>
				<div class="m-menu-body">
					${items.map(item => `
						<button class="m-menu-item${item.danger ? ' m-menu-item--danger' : ''}" type="button"
							data-action="${item.action}">
							<span class="m-menu-icon"><i class="fas ${item.icon}"></i></span>
							<span>${item.label}</span>
							<i class="fas fa-chevron-right m-menu-chevron"></i>
						</button>`).join('')}
				</div>
			</div>`;
		mask.addEventListener('click', (event) => {
			if (event.target === mask || event.target.closest('[data-close]')) {
				this.closeAndroidMenu();
				return;
			}
			const action = event.target.closest('[data-action]')?.dataset.action;
			if (action) this.runAndroidMenuAction(action);
		});
		document.body.appendChild(mask);
		this.androidMenu = mask;
		requestAnimationFrame(() => mask.classList.add('visible'));
	}

	closeAndroidMenu() {
		const mask = this.androidMenu;
		if (!mask) return;
		this.androidMenu = null;
		mask.classList.remove('visible');
		setTimeout(() => mask.remove(), 180);
	}

	runAndroidMenuAction(action) {
		this.closeAndroidMenu();
		const api = window.LunarAndroid;
		switch (action) {
			case 'settings': api.openServerSettings?.(); break;
			case 'permission': api.openAppSettings?.(); break;
			case 'floating': api.enterFloating?.(); break;
			case 'reload': api.reloadWebUi?.(); break;
			case 'exit': api.exitApp?.(); break;
		}
	}

	// ==== 头像：群头像堆叠与“我”的头像共用一份自定义头像 ====
	initAvatar() {
		const img = document.getElementById('userAvatarImg');
		const btn = document.getElementById('userAvatarBtn');
		this.refreshMyAvatar();

		btn?.addEventListener('click', async () => {
			await Avatar.openAvatarPicker({ name: this.userName });
			this.refreshMyAvatar();
		});
		window.addEventListener('lunar:avatar-change', () => this.refreshMyAvatar());
		// 称呼在头像弹窗内修改：同步当前会话的称呼与默认头像首字
		window.addEventListener('lunar:user-name-change', (event) => {
			const name = event.detail && event.detail.name;
			if (!name) return;
			this.userName = name;
			this.refreshMyAvatar();
		});
	}

	refreshMyAvatar() {
		const img = document.getElementById('userAvatarImg');
		const stackImg = document.getElementById('groupSelfAvatar');
		Avatar.applyAvatarImage(img, 'user', this.userName);
		if (stackImg) Avatar.applyAvatarImage(stackImg, 'user', this.userName);
	}

	// ==== @ 提及：输入 @ 选择 月华 / 琉璃 ====
	initMentions() {
		const menu = document.getElementById('mentionMenu');
		attachMentionMenu(this.messageInput, menu);
	}

	// ==== 聊天记录 ====
	initHistoryView() {
		this.historyView = new HistoryView({
			scrollEl: document.getElementById('historyScroll'),
			listEl: document.getElementById('historyList'),
			statusEl: document.getElementById('historyStatus'),
			isQuoted: id => this.quotes.some(item => item.id && item.id === id),
			onQuote: (record, identity) => this.toggleQuote(record, identity),
			onCopy: record => this.copyMessage(record),
			onJumpToQuote: id => this.jumpToQuote(id)
		});
		this.historyView.open();
	}

	// ==== 连续语音对话（AEC + VAD 自动录音发送） ====
	initVoiceChat() {
		// 语音状态变更：更新麦克风按钮与模型区状态标识
		VoiceChat.onStatusChange((state) => this.updateVoiceUI(state));

		// 语音错误回调
		VoiceChat.onError((errorType, reason) => {
			// 悬浮窗模式下用边框颜色提示失败
			window.LunarAndroid?.setVoiceState?.('error');
			switch (errorType) {
				case 'not-allowed':
					Toast.error('麦克风权限被拒绝，请在浏览器设置中允许麦克风访问');
					break;
				case 'unsupported':
					Toast.warning(reason || '当前环境不支持连续语音');
					break;
				case 'send-failed':
					Toast.error(reason || '语音发送失败');
					break;
			}
		});

		this.voiceBtn?.addEventListener('click', async () => {
			const enabled = await VoiceChat.toggle();
			if (enabled) {
				Toast.success('连续语音已开启', 2500);
			} else {
				Toast.info('连续语音已关闭', 2000);
			}
		});

		// 安卓专属：进入悬浮窗语音（页面退到后台，只留头像）
		document.getElementById('floatingBtn')?.addEventListener('click', () => {
			window.LunarAndroid?.enterFloating?.();
		});
	}

	/** 麦克风按钮状态：idle 待机 / listening 持续监听 / capturing 正在采集用户语音（仅按钮呈现，无气泡提示） */
	updateVoiceUI(state) {
		// 同步给安卓悬浮窗：边框颜色与文字标签据此变化；
		// 从监听/录音回到 idle 表示用户主动关闭，单独发 off 让悬浮窗显示「已关闭」
		const previous = this.lastVoiceState;
		this.lastVoiceState = state;
		if (state === 'idle'
			&& (previous === 'listening' || previous === 'capturing' || previous === 'waiting')) {
			window.LunarAndroid?.setVoiceState?.('off');
		} else {
			window.LunarAndroid?.setVoiceState?.(state);
		}
		if (!this.voiceBtn) return;
		this.voiceBtn.classList.toggle('listening', state === 'listening');
		this.voiceBtn.classList.toggle('capturing', state === 'capturing');
		this.voiceBtn.classList.toggle('waiting', state === 'waiting');
		if (state === 'capturing') {
			this.voiceBtn.title = '正在聆听你的声音…';
			this.voiceBtn.innerHTML = '<i class="fas fa-microphone-lines"></i>';
		} else if (state === 'waiting') {
			this.voiceBtn.title = '等待月华回应或语音播放完成…';
			this.voiceBtn.innerHTML = '<i class="fas fa-hourglass-half"></i>';
		} else if (state === 'listening') {
			this.voiceBtn.title = '连续语音对话中（点击关闭）';
			this.voiceBtn.innerHTML = '<i class="fas fa-headset"></i>';
		} else {
			this.voiceBtn.title = '开启连续语音对话';
			this.voiceBtn.innerHTML = '<i class="fas fa-microphone"></i>';
		}
	}

	initEventListeners() {
		this.sendButton?.addEventListener('click', () => this.handleSend());
		this.messageInput?.addEventListener('keydown', (e) => {
			if (e.key === 'Enter' && !e.shiftKey) {
				e.preventDefault();
				this.handleSend();
			}
		});
		// 输入内容变化：实时切换「文件导入 / 发送」按钮
		this.messageInput?.addEventListener('input', () => {
			this.autoResizeTextarea();
			this.updateActionButton();
		});

		// 文件导入按钮 → 触发系统文件选择器
		this.fileImportBtn?.addEventListener('click', () => this.fileInput?.click());
		this.fileInput?.addEventListener('change', (e) => {
			const files = e.target.files;
			if (files && files.length) this.fileManager.handleFileSelect(Array.from(files));
			e.target.value = '';
		});
		this.quoteClearBtn?.addEventListener('click', () => this.clearQuotes());

		// 初始为「空状态」：显示文件导入按钮
		this.updateActionButton();
	}

	// ==== 引用（右拖消息触发） ====

	/** 选中 / 取消选中一条消息作为引用（重复右拖即取消） */
	toggleQuote(record, identity) {
		if (!record) return;
		const index = this.quotes.findIndex(item => item.id && item.id === record.id);
		if (index >= 0) {
			this.quotes.splice(index, 1);
		} else {
			if (this.quotes.length >= MAX_QUOTED_MESSAGES) {
				Toast.info(`最多同时引用 ${MAX_QUOTED_MESSAGES} 条消息`);
				return;
			}
			const snapshot = quoteSnapshotOf(record, identity, this.userName);
			if (!snapshot) return;
			this.quotes.push(snapshot);
		}
		this.renderQuoteTray();
		this.historyView?.syncQuoteSelection();
		this.messageInput?.focus({ preventScroll: true });
	}

	clearQuotes() {
		this.quotes = [];
		this.renderQuoteTray();
		this.historyView?.syncQuoteSelection();
	}

	renderQuoteTray() {
		if (!this.quoteTray || !this.quoteTrayList) return;
		if (!this.quotes.length) {
			this.quoteTray.hidden = true;
			this.quoteTrayList.innerHTML = '';
			this.updateActionButton();
			return;
		}
		this.quoteTray.hidden = false;
		this.quoteTrayList.innerHTML = '';
		this.updateActionButton();
		this.quotes.forEach((quote, index) => {
			const chip = document.createElement('div');
			chip.className = 'quote-chip';
			const sender = document.createElement('span');
			sender.className = 'quote-chip-sender';
			sender.textContent = quote.sender || '消息';
			const text = document.createElement('span');
			text.className = 'quote-chip-text';
			text.textContent = quotePreview(quote);
			const remove = document.createElement('button');
			remove.type = 'button';
			remove.className = 'quote-chip-remove';
			remove.title = '取消引用';
			remove.innerHTML = '<i class="fas fa-times"></i>';
			remove.addEventListener('click', () => {
				this.quotes.splice(index, 1);
				this.renderQuoteTray();
				this.historyView?.syncQuoteSelection();
			});
			chip.appendChild(sender);
			chip.appendChild(text);
			chip.appendChild(remove);
			this.quoteTrayList.appendChild(chip);
		});
	}

	/** 双击气泡复制消息文本 */
	async copyMessage(record) {
		const text = copyableMessageText(record);
		if (!text) {
			Toast.info('这条消息没有可复制的文本');
			return;
		}
		const ok = await copyToClipboard(text);
		if (ok) Toast.success('已复制');
		else Toast.error('复制失败');
	}

	/** 点击引用块定位到被引用的消息 */
	jumpToQuote(id) {
		if (!id) return;
		if (!this.historyView?.flashMessage(id)) {
			Toast.info('这条消息不在当前记录中');
		}
	}

	/**
	 * 输入框空状态时显示文件导入按钮，有内容（文字或待发送附件）时显示发送按钮
	 */
	updateActionButton() {
		const hasText = !!this.messageInput?.value.trim();
		const hasFiles = !!this.fileManager && this.fileManager.previews.length > 0;
		const showSend = hasText || hasFiles || this.quotes.length > 0 || this.isLoading;
		this.sendButton?.toggleAttribute('hidden', !showSend);
		this.fileImportBtn?.toggleAttribute('hidden', showSend);
	}

	autoResizeTextarea() {
		if (this.messageInput) {
			this.messageInput.style.height = 'auto';
			this.messageInput.style.height = Math.min(this.messageInput.scrollHeight, 120) + 'px';
		}
	}

	initWebSocket() {
		// 与主控端保持一致：WebSocket 连接同源 /ws（HTTP 直连时为后端端口，HTTPS 代理时走代理隧道）
		// channel=message-terminal 为该终端声明的接入频道（供控制台在线探针识别）
		const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
		const wsUrl = `${protocol}//${window.location.host}/ws?channel=message-terminal`;
		this.wsClient = new WebSocketClient(wsUrl);
		this.wsClient.onMessage((message) => this.handleWebSocketMessage(message));
		this.wsClient.onError((error) => { console.error('WebSocket error:', error); this.showError('连接错误，请刷新页面'); });
		// 断线后不再有状态点送达，先收回顶栏的「思考中」
		this.wsClient.onStatus((status) => {
			if (status === 'closed' || status === 'failed' || status === 'reconnecting') this.agentStatus?.reset();
		});
		this.wsClient.connect();
	}

	async handleWebSocketMessage(message) {
		switch (message.type) {
			case 'context':
				await this.handleContextMessage(message.data || {});
				break;

			case 'image': {
				// 图片（表情包 / 绘制结果）只是本轮的过程内容，不是收尾信号：
				// 同一轮后面还会推送携带 TTS 的正文字段，这里若提前恢复收音会把 TTS 当成用户语音。
				// 终稿由 context(auto=false) 统一负责恢复。
				const data = message.data || {};
				const images = data.images || [];
				const label = data.sticker ? '表情包' : '图片';
				for (let index = 0; index < images.length; index += 1) {
					const image = images[index];
					// 图片统一以 URL 传递：/file/read/... 与 http(s):// 直接使用；其余走服务读取端点
					const imageUrl = (image.startsWith('data:') || image.startsWith('http') || image.startsWith('/'))
						? image
						: '/file/read/' + image.replace(/^\.?\//, '');
					// 先进入历史列表，再弹预览
					this.historyView?.appendLive({
						id: Array.isArray(data.ids) ? data.ids[index] || undefined : undefined,
						role: 'assistant', categories: ['image'], content: '',
						sender: data.sender || '',
						imageSrc: imageUrl, imageLabel: label, timestamp: Date.now()
					});
					if (window.previewImage) {
						window.previewImage(imageUrl, label);
					}
				}
				break;
			}

			case 'engine': {
				// 引擎控制消息：仅供引擎侧消费，不在响应展示区显示；
				// 智能体运行状态同时写进顶栏状态行与安卓悬浮窗，两处说的是同一件事。
				const engine = message.data || {};
				if (engine.type === 'agent_status') {
					const state = engine.payload && engine.payload.state;
					if (state) {
						this.agentStatus?.set(state);
						window.LunarAndroid?.setAgentState?.(state);
					}
				}
				break;
			}

			case 'user_message': {
				// 用户消息回执：后端入队即广播正式记录，与本地临时气泡共用同一 id
				const record = message.data || {};
				if (!record.id) break;
				this.historyView?.appendLive({
					id: record.id,
					role: 'user',
					sender: record.sender || '',
					categories: Array.isArray(record.categories) && record.categories.length ? record.categories : ['text'],
					content: record.content || '',
					pending: !!record.pending,
					attachments: record.attachments,
					quotes: record.quotes,
					timestamp: Number(record.timestamp) || Date.now()
				});
				break;
			}

			case 'error':
				// 推理失败也视为本轮结束：没有 TTS，直接恢复收音
				VoiceChat.notifyAssistantReply({ hasAudio: false });
				this.showError(message.data?.content || '发生错误');
				this.setLoadingState(false);
				break;
		}
	}

	/**
	 * 处理 context 类型消息：文本与音频都进入聊天记录，音频由用户手动重播。
	 * 文字渲染不依赖任何音频事件（decode/start/ended），音频失败也不影响已显示的文本。
	 */
	async handleContextMessage(data) {
		const subType = data.type || 'text';
		const content = data.content || '';
		const audio = data.audio || '';

		// 只把正式正文（auto=false）视为本轮推理结束：本轮音频不自动播放，立即恢复收音。
		if (!data.auto) {
			VoiceChat.notifyAssistantReply({ hasAudio: false });
		}

		// 音乐创作消息：只进消息记录，由历史视图渲染唯一的音乐卡
		if (subType === 'music') {
			this.historyView?.appendLive({
				id: data.id || undefined,
				role: 'assistant', categories: ['music'], content: '', audio,
				sender: data.sender || '',
				musicTitle: data.title || '', musicSummary: data.summary || '',
				musicDuration: Number(data.duration) || 0,
				// 带演唱时间轴的歌词：播放器据此同步高亮
				musicLyrics: Array.isArray(data.lyrics) ? data.lyrics : [],
				// MV 页面字段只在完整 MV 的音乐消息上出现，带进记录供音乐卡渲染「打开 MV」
				mvUrl: data.mvUrl || '', mvHandle: data.mvHandle || '', mvPath: data.mvPath || '',
				timestamp: Date.now()
			});
			this.setLoadingState(false);
			return;
		}
		// 文本先落到历史视图（与主控端 addMessage 同序）
		if (content) {
			this.historyView?.appendLive({
				id: data.id || undefined,
				role: 'assistant',
				categories: audio ? ['text', 'voice'] : ['text'],
				content,
				audio,
				sender: data.sender || '',
				timestamp: Date.now()
			});
		}
		this.setLoadingState(false);
	}

	/** 纯附件消息的默认说明文字（保证消息里有发送者前缀可解析）。 */
	describeAttachments() {
		const previews = this.fileManager ? this.fileManager.previews : [];
		if (previews.some(preview => preview.type === 'image')) return '发送了一张图片';
		if (previews.some(preview => preview.type === 'video')) return '发送了一段视频';
		if (previews.some(preview => preview.type === 'audio')) return '发送了一段语音';
		return '发送了附件';
	}

	async handleSend(fallbackText = '') {
		const typed = this.messageInput?.value.trim();
		const hasFiles = !!this.fileManager && this.fileManager.previews.length > 0;
		const quotes = this.quotes.slice();
		if (!typed && !hasFiles && !quotes.length) return;
		if (this.isLoading) return;
		// 附件消息同样带发送者前缀，否则各端会把它显示成自己发的
		const text = typed || (hasFiles ? (fallbackText || this.describeAttachments()) : '');

		this.setLoadingState(true);

		// ==== 乐观渲染：先上屏，再上传/落库（不等服务端回执） ====
		const localId = `live-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
		const previews = this.fileManager ? this.fileManager.previews.slice() : [];
		const categories = new Set();
		if (text) categories.add('text');
		const optimisticAttachments = [];
		for (const preview of previews) {
			if (preview.type === 'image' || preview.type === 'video' || preview.type === 'audio') {
				// 独立 blob URL：清空待发送预览时不会连带撤销已上屏消息的图片
				optimisticAttachments.push({
					type: preview.type,
					src: URL.createObjectURL(preview.file),
					label: preview.name
				});
			} else {
				// 非媒体文件：本地气泡保留文件名与大小（信封内对应 name / bytes）
				optimisticAttachments.push({
					type: 'file',
					label: preview.name,
					size: formatFileSize(preview.file.size)
				});
			}
			if (preview.type === 'image' || preview.type === 'video') categories.add('image');
			else if (preview.type === 'audio') categories.add('voice');
			else categories.add('file');
		}
		this.historyView?.appendLive({
			id: localId,
			role: 'user',
			sender: this.userName,
			categories: categories.size ? Array.from(categories) : ['text'],
			content: text,
			attachments: optimisticAttachments.length ? optimisticAttachments : undefined,
			quotes: quotes.length ? quotes : undefined,
			status: 'sending',
			timestamp: Date.now()
		});

		try {
			// 附件上传并构建内容信封（图片/视频/音频/文本文件）
			let contentBlocks = [];
			if (hasFiles) {
				const results = await Promise.all(
					this.fileManager.previews.map(p => this.fileManager.processFileUpload(p))
				);
				contentBlocks = await this.fileManager.buildFileContentBlocks(results);
			}

			// 输入框里的 URL 由前端抽成 webpage 信封，正文保持纯文本
			const textSplit = await extractWebpageEnvelopes(text);
			contentBlocks.push(...textSplit.envelopes);

			// QQ 适配器标准格式：主文本带用户名前缀（与主控端一致）
			// 引用块放在内容块最前，正文前缀保留以保证消息可被识别为「自己发的」
			const prefix = getUserNamePrefix();
			const bodyText = textSplit.text
				? prefix + textSplit.text
				: (contentBlocks.length || quotes.length ? prefix : '');
			const quoteBlock = quotes.length
				? { type: 'quote', quote: { messages: quotes } }
				: null;
			let content;
			if (contentBlocks.length || quoteBlock) {
				const blocks = [];
				if (quoteBlock) blocks.push(quoteBlock);
				if (bodyText) blocks.push({ type: 'text', text: bodyText });
				blocks.push(...contentBlocks);
				content = blocks;
			} else {
				content = bodyText;
			}

			await sendMessages([{ id: localId, role: 'user', content }]);

			// 发送成功后清空输入、待发送附件与引用条
			this.historyView?.updateLiveStatus(localId, 'sent');
			this.messageInput.value = '';
			this.autoResizeTextarea();
			this.fileManager.clearFilePreviews();
			this.clearQuotes();
		} catch (error) {
			console.error('Send error:', error);
			// 失败：消息气泡标记失败，输入、附件与引用保留，用户可直接重试
			this.historyView?.updateLiveStatus(localId, 'failed');
			this.showError(error instanceof Error ? error.message : '发送失败');
		} finally {
			this.setLoadingState(false);
		}
	}

	setLoadingState(loading) {
		this.isLoading = loading;
		if (this.sendButton) {
			this.sendButton.disabled = loading;
			this.sendButton.innerHTML = loading
				? '<span class="loading-indicator"></span>'
				: '<i class="fas fa-paper-plane"></i>';
		}
		this.updateActionButton();
	}

	showError(message) {
		if (this.errorToast) {
			this.errorToast.textContent = message;
			this.errorToast.classList.add('visible');
			setTimeout(() => { this.errorToast?.classList.remove('visible'); }, 3000);
		}
	}
}

document.addEventListener('DOMContentLoaded', () => {
	window.app = new LunarCoreApp();
});
