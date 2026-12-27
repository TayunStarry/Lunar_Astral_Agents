// ============================================================
//  星月智能 · 主控端 — WebSocket 消息处理与连接管理
// ============================================================

function updateConnectionStatusUI(state) {
    if (state === 'connected') {
        sendButton.classList.add('connected');
    } else {
        sendButton.classList.remove('connected');
    }
}

// ---------- 智能体运行状态 ----------
// 状态行的落位与文案由共享层 core/agent-status.js 提供；
// 这里只负责把引擎帧里的状态转交过去，不根据消息内容反推。
let agentStatusView = null;

function agentStatusOf() {
    if (!agentStatusView) {
        const host = document.querySelector('.chat-peer-status');
        if (!host) return null;
        agentStatusView = new window.LunarShared.agentStatus.AgentStatusView(host);
    }
    return agentStatusView;
}

// ---------- WebSocket 消息处理 ----------
function handleWebSocketMessage(msg) {
    const type = msg.type || '';
    const data = msg.data || {};

    if (type === 'context') {
        const subType = data.type || 'text';
        const content = data.content || '';
        const audio = data.audio || '';

        // 生活事件场景气泡：居中虚线气泡展示场景上下文，不参与本轮回复收尾判定。
        if (subType === 'life_event') {
            addMessage({
                id: data.id || generateId(), role: 'event', categories: ['life_event'], content,
                timestamp: Date.now()
            }, { fallbackDedup: !data.id });
            return;
        }

        // 只把正式正文（auto=false）视为本轮推理结束，立即恢复收音。
        // 聊天页不自动朗读 TTS：语音只由桌面悬浮窗播放，这里不等待音频队列。
        if (!data.auto) {
            notifyVoiceAssistantReply({ hasAudio: false });
        }

        if (subType === 'music') {
            // 后端已渲染演奏音频：统一携带音频地址与标题 / 描述 / 时长
            // mvUrl 等 MV 字段只在完整 MV 的音乐消息上出现，带进消息对象供音乐卡渲染入口
            addMessage({
                id: data.id || generateId(), role: 'assistant', categories: ['music'], content: '',
                sender: data.sender || '',
                musicAudio: audio, musicTitle: data.title || '', musicSummary: data.summary || '',
                musicDuration: Number(data.duration) || 0,
                // 带演唱时间轴的歌词：播放器据此同步高亮
                musicLyrics: Array.isArray(data.lyrics) ? data.lyrics : [],
                mvUrl: data.mvUrl || '', mvHandle: data.mvHandle || '', mvPath: data.mvPath || '',
                timestamp: Date.now()
            }, { fallbackDedup: !data.id });
            return;
        }

        // 资源收录回执：渲染为可点击的资源图标（按钮），点击把该资源句柄载入输入框。
        // 模型可能在回复中回显 `[已收录] @D.003 文件名.md`，按回执渲染以保持可点击。
        // 正文可能带 `[用户: 月华]: ` 前缀，先剥掉再判断回执。
        const body = window.LunarShared?.avatar?.stripDisplayPrefix?.(content, 'assistant') ?? content;
        const fileNotice = /^\[已收录\]\s*(@[DIVAGU]\.\d{3,})\s*(.*)$/.exec(body.trim());
        if (fileNotice) {
            addMessage({
                id: data.id || generateId(), role: 'assistant', categories: ['text', 'file'],
                content: fileNotice[0], fileRef: fileNotice[1], fileLabel: fileNotice[2] || fileNotice[1],
                timestamp: Date.now()
            }, { fallbackDedup: !data.id });
            return;
        }
        // 文本 / 思考 / 代码等上下文消息（可能携带 TTS 音频，也可能是一条网络句柄卡片）
        const categories = ['text'];
        if (audio) categories.push('voice');
        addMessage({
            id: data.id || generateId(), role: 'assistant', categories, sender: data.sender || '',
            content, audio: audio || '',
            timestamp: Date.now()
        }, { fallbackDedup: !data.id });
        // TTS 自动朗读只属于悬浮窗；聊天页仅保留音频地址供用户手动重播
        return;
    }

    if (type === 'image') {
        // 图片（表情包 / 绘制结果）只是本轮的过程内容，不是收尾信号：
        // 同一轮后面还会推送携带 TTS 的正文字段，这里若提前恢复收音会把 TTS 当成用户语音。
        // 终稿由 context(auto=false) 统一负责恢复。
        const images = data.images || [];
        const isSticker = !!data.sticker;
        images.forEach((img, index) => {
            // 图片统一以 URL 传递：/file/read/... 与 http(s):// 直接使用；data: 仅兼容历史消息
            const src = (img.startsWith('data:') || img.startsWith('http') || img.startsWith('/'))
                ? img
                : ('/file/read/' + img.replace(/^\.?\//, ''));
            const id = Array.isArray(data.ids) && data.ids[index] ? data.ids[index] : generateId();
            addMessage({ id, role: 'assistant', categories: ['image'], content: '', sender: data.sender || '', imageSrc: src, imageLabel: isSticker ? '表情包' : '图片', timestamp: Date.now() },
                { fallbackDedup: !(Array.isArray(data.ids) && data.ids[index]) });
        });
        return;
    }

    // 用户消息回执：后端入队时立即广播正式记录，与本地临时气泡共用同一个 id
    if (type === 'user_message') {
        if (!data || !data.id) return;
        addMessage({
            id: data.id,
            role: 'user',
            categories: Array.isArray(data.categories) && data.categories.length ? data.categories : ['text'],
            content: data.content || '',
            attachments: data.attachments,
            quotes: data.quotes,
            sender: data.sender || '',
            pending: !!data.pending,
            timestamp: Number(data.timestamp) || Date.now()
        });
        return;
    }

    // 引擎控制消息（动作/移动指令等）：不在聊天区展示原文；
    // agent_status 转交状态行，其余帧（动作、移动、TTS 指令）交给人物引擎
    if (type === 'engine') {
        const state = window.LunarShared?.agentStatus?.parseAgentStatus(msg);
        if (state) agentStatusOf()?.set(state);
        return;
    }

    // 未知格式：以 JSON 文本兜底展示
    addMessage({ id: generateId(), role: 'assistant', categories: ['text'], content: '```json\n' + JSON.stringify(msg, null, 2) + '\n```', timestamp: Date.now() });
}

// ---------- WebSocket 连接管理（共享层适配） ----------
// 连接、自动重连、消息分发统一由 /assets/core/socket.js 实现；
// 主控端保留 3 次、1.5 倍递增的退避曲线与连接状态 UI。
let desktopSocketClient = null;

function connectWebSocket() {
    if (!desktopSocketClient) {
        desktopSocketClient = new window.LunarShared.WebSocketClient(WS_URL, {
            maxReconnectAttempts: MAX_RECONNECT_ATTEMPTS,
            getReconnectDelay: attempt => RECONNECT_BASE_DELAY * Math.pow(1.5, attempt - 1),
            onSocketChange: socket => { ws = socket; },
            onStatus: (status, detail) => {
                if (status === 'open') {
                    reconnectAttempts = 0;
                    backendConnected = true;
                    updateConnectionStatusUI('connected');
                } else if (status === 'reconnecting') {
                    reconnectAttempts = detail.attempt || reconnectAttempts;
                    reconnectTimer = desktopSocketClient.reconnectTimer;
                    backendConnected = false;
                    updateConnectionStatusUI('disconnected');
                    // 断线后不再有状态点送达，先收回「思考中」，避免留在最后一帧上
                    agentStatusView?.reset();
                } else if (status === 'failed') {
                    reconnectAttempts = detail.attempts || reconnectAttempts;
                    backendConnected = false;
                    updateConnectionStatusUI('failed');
                    agentStatusView?.reset();
                    showToast('后端连接失败，已进入本地模式', 'error');
                } else if (status === 'closed' || status === 'error') {
                    backendConnected = false;
                    updateConnectionStatusUI('disconnected');
                    agentStatusView?.reset();
                }
            }
        });
        desktopSocketClient.onMessage(handleWebSocketMessage);
        // 非 JSON 消息按纯文本渲染（与旧行为一致）
        desktopSocketClient.onParseError(raw => {
            addMessage({ id: generateId(), role: 'assistant', categories: ['text'], content: raw, timestamp: Date.now() });
        });
    }
    desktopSocketClient.connect();
}

function disconnectWebSocket() {
    manualClose = true;
    desktopSocketClient?.disconnect();
    desktopSocketClient = null;
    ws = null;
}
