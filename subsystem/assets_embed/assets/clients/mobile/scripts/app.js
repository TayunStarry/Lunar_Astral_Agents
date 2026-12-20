import { WebSocketClient } from '/assets/core/socket.js';
import { AudioQueue } from './tts.js';
import { VoiceChat } from './voice.js';
import { Toast } from './toast.js';
import { sendMessages } from './fetch.js';
import { initUserName, getUserNamePrefix, getUserName } from './username.js';
import { setupRendererFrame as setupSharedRendererFrame } from '/assets/core/renderer.js';
import { FilePreviewManager } from './file-manager.js';
import { HistoryView } from './history-view.js';
import { createModeSwitcher } from './view-switch.js';
import { initAppearance } from './background-sheet.js';
import { extractWebpageEnvelopes } from '/assets/core/media.js';
import { formatFileSize } from './file.js';
import * as Avatar from '/assets/core/avatar.js';
import { attachMentionMenu } from '/assets/core/mentions.js';
import { AgentStatusView } from '/assets/core/agent-status.js';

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
	modeSwitcher = null;
	userName = '我';
	/** 上一次语音状态：用于识别「用户主动关闭语音」并通知安卓悬浮窗 */
	lastVoiceState = 'idle';
	/** 顶栏运行状态视图：待机时还原「3 人 · 成员」 */
	agentStatus = null;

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
		initAppearance();
		this.initVoiceChat();
		this.initEventListeners();
		this.initHistoryView();
		this.initWebSocket();
		this.setupRendererFrame();
	}

	initElements() {
		this.messageInput = document.getElementById('messageInput');
		this.sendButton = document.getElementById('sendButton');
		this.errorToast = document.getElementById('errorToast');
		this.voiceBtn = document.getElementById('voiceBtn');
		this.fileImportBtn = document.getElementById('fileImportBtn');
		this.fileInput = document.getElementById('fileInput');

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

	// ==== 两态切换：聊天 / 桌宠 ====
	initHistoryView() {
		const panel = document.getElementById('mainContainerPanel');
		const historyEl = document.getElementById('historyView');
		this.historyView = new HistoryView({
			scrollEl: document.getElementById('historyScroll'),
			listEl: document.getElementById('historyList'),
			statusEl: document.getElementById('historyStatus')
		});
		const buttons = Array.from(
			document.querySelectorAll('.m-head-actions [data-mode], #modeBar .mode-btn')
		);
		this.modeSwitcher = createModeSwitcher({
			panel,
			input: this.messageInput,
			buttons,
			onMode: (mode) => {
				const showHistory = mode !== 'pet';
				historyEl?.setAttribute('aria-hidden', showHistory ? 'false' : 'true');
				if (showHistory) {
					this.historyView.open();
					// 离开桌宠模式即停止自动朗读，并让连续语音立即恢复收音
					AudioQueue.stop();
					VoiceChat.notifyAssistantReply({ hasAudio: false });
				}
			}
		});
	}

	/** 仅桌宠模式等价于悬浮窗，具备 TTS 自动朗读能力。 */
	isPetMode() {
		return this.modeSwitcher?.getMode?.() === 'pet';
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

		// 初始为「空状态」：显示文件导入按钮
		this.updateActionButton();
	}

	/**
	 * 输入框空状态时显示文件导入按钮，有内容（文字或待发送附件）时显示发送按钮
	 */
	updateActionButton() {
		const hasText = !!this.messageInput?.value.trim();
		const hasFiles = !!this.fileManager && this.fileManager.previews.length > 0;
		const showSend = hasText || hasFiles || this.isLoading;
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
		// 与电脑端保持一致：WebSocket 连接同源 /ws（HTTP 直连时为后端端口，HTTPS 代理时走代理隧道）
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

	/**
	 * 渲染引擎 iframe：按 config/general.yaml 的 system.character_renderer 选择
	 * 月岩引擎（lunar.rendering_engine）、Live2D 引擎层（lunar.live2d_engine）
	 * 或 GIF 动图引擎（lunar.gif_engine）。
	 * WsBridge 连接同源 /ws，与主 WebSocket 连接保持一致（与电脑端 main.js 一致）；
	 * 配置读取失败或取值非法时回退 bedrock。
	 */
	async setupRendererFrame() {
		await setupSharedRendererFrame('rendererFrame');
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
	 * 处理 context 类型消息：先渲染文本；仅桌宠模式异步自动朗读。
	 * 文字渲染不依赖任何音频事件（decode/start/ended），音频失败也不影响已显示的文本。
	 */
	async handleContextMessage(data) {
		const subType = data.type || 'text';
		const content = data.content || '';
		const audio = data.audio || '';
		// 聊天页只保留音频地址供用户手动重播；自动朗读仅在桌宠模式（等价悬浮窗）启用
		const autoTts = this.isPetMode();

		// 只把正式正文（auto=false）视为本轮推理结束：
		// 桌宠模式有 TTS 时等队列播放完再恢复收音；其余场景立即恢复。
		if (!data.auto) {
			VoiceChat.notifyAssistantReply({
				hasAudio: autoTts && subType !== 'music' && !!audio,
				autoPlay: autoTts
			});
		}

		// 音乐创作消息：只进消息记录，由历史视图渲染唯一的音乐卡
		if (subType === 'music') {
			this.historyView?.appendLive({
				id: data.id || undefined,
				role: 'assistant', categories: ['music'], content: '', audio,
				sender: data.sender || '',
				musicTitle: data.title || '', musicSummary: data.summary || '',
				musicDuration: Number(data.duration) || 0,
				// 带演唱时间轴的歌词：播放器据此同步高亮（纯音乐为空）
				musicLyrics: Array.isArray(data.lyrics) ? data.lyrics : [],
				// MV 页面字段只在完整 MV 的音乐消息上出现，带进记录供音乐卡渲染「打开 MV」
				mvUrl: data.mvUrl || '', mvHandle: data.mvHandle || '', mvPath: data.mvPath || '',
				timestamp: Date.now()
			});
			this.setLoadingState(false);
			return;
		}
		// 文本先落到历史视图（与桌面端 addMessage 同序），再按桌宠模式决定是否播报
		if (content) {
			this.historyView?.appendLive({
				id: data.id || undefined,
				role: 'assistant',
				categories: audio ? ['text', 'voice'] : ['text'],
				content,
				audio,
				sender: data.sender || '',
				// 观影卡片随正文一起到达：历史视图优先用这两个字段建卡
				biliUrl: data.biliUrl || '', biliTitle: data.biliTitle || '',
				timestamp: Date.now()
			});
		}
		if (audio && autoTts) {
			AudioQueue.enqueue(audio);
			VoiceChat.onAudioPlaybackChange();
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
		if (!typed && !hasFiles) return;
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

			// QQ 适配器标准格式：主文本带用户名前缀（与电脑端一致）
			let content;
			if (contentBlocks.length) {
				content = [
					...(textSplit.text ? [{ type: 'text', text: getUserNamePrefix() + textSplit.text }] : []),
					...contentBlocks,
				];
			} else {
				content = getUserNamePrefix() + textSplit.text;
			}

			await sendMessages([{ id: localId, role: 'user', content }]);

			// 发送成功后清空输入与待发送附件
			this.historyView?.updateLiveStatus(localId, 'sent');
			this.messageInput.value = '';
			this.autoResizeTextarea();
			this.fileManager.clearFilePreviews();
		} catch (error) {
			console.error('Send error:', error);
			// 失败：消息气泡标记失败，输入与附件保留，用户可直接重试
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
