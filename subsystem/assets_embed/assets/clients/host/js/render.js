// ============================================================
//  星月智能 · 主控端— 消息元素渲染（分类徽标 / 主体结构 / 手势）
// ============================================================

// ---------- 消息渲染 ----------
const CATEGORY_META = {
    text: { label: '文本', icon: 'fa-align-left', cls: 'badge-text' },
    file: { label: '文件', icon: 'fa-file-lines', cls: 'badge-file' },
    image: { label: '图片', icon: 'fa-image', cls: 'badge-image' },
    voice: { label: '语音', icon: 'fa-volume-high', cls: 'badge-voice' },
    music: { label: '音乐', icon: 'fa-music', cls: 'badge-music' }
};

/**
 * 从用户消息正文中拆出资源引用句柄，返回纯文本与引用条目
 *
 * 前端只下发规范句柄（@D.003 / @I.007 …），用户气泡里的句柄应渲染为
 * 可点击的引用按钮，并显示句柄对应的文件名 —— 用户需要一眼看出
 * "这句话是对哪份资料说的"，而不是看到一串裸文本。
 *
 * @param content 用户消息正文
 * @returns plain：去掉引用标记后的正文；refs：按出现顺序的引用条目
 */
function extractUserRefs(content) {
    // 网络句柄（@V / @U）由共享卡片渲染，不再作为文件引用按钮处理
    const pattern = /@[DIAG]\.\d{3,}(?:\|(?:§\d+|L\d+-\d+))?/g;
    const refs = [];
    const plain = String(content || '').replace(pattern, match => {
        refs.push({ id: match, label: match.slice(1).replace(/\|\S+$/, '') });
        return '';
    });
    return { plain: plain.replace(/\s+/g, ' ').trim(), refs };
}

/** 构建行内引用按钮（用户气泡内联展示；点击把该引用载入输入框） */
function buildInlineRefPill(ref) {
    const pill = document.createElement('span');
    // 复用既有的行内引用样式（与历史上 [#file.ext] 内联引用同一套视觉）
    pill.className = 'file-ref-inline';
    pill.title = `点击载入引用 ${ref.id}`;
    const icon = document.createElement('i');
    icon.className = 'fas fa-file-alt';
    const name = document.createElement('span');
    // 展示句柄对应的文件名；解析完成前先显示句柄，避免空白
    name.textContent = resourceNameCache.get(baseResourceHandle(ref.id)) || ref.id;
    name.title = ref.id;
    resolveResourceName(ref.id).then(label => {
        if (label) name.textContent = label;
    });
    pill.appendChild(icon);
    pill.appendChild(name);
    pill.addEventListener('click', () => addFileReference(ref.id));
    return pill;
}

/**
 * 渲染用户消息正文：文件引用渲染为按钮，其余文本按 Markdown 渲染
 *
 * @param el 消息元素
 * @param content 用户消息正文
 * @returns 渲染完成的 Promise
 */
function fillUserMessageContent(el, content) {
    const contentDiv = el.querySelector('.markdown-content');
    if (!contentDiv) return Promise.resolve(el);
    const { plain, refs } = extractUserRefs(content);
    if (refs.length === 0) {
        if (!plain) return Promise.resolve(el);
        return fillMarkdownContent(el, plain);
    }
    const line = document.createElement('div');
    line.className = 'message-ref-line';
    refs.forEach(ref => line.appendChild(buildInlineRefPill(ref)));
    if (plain) {
        const textSpan = document.createElement('span');
        textSpan.className = 'message-ref-text';
        textSpan.textContent = plain;
        line.appendChild(textSpan);
    }
    contentDiv.appendChild(line);
    return Promise.resolve(el);
}

function buildCategoryBadges(categories) {
    return (categories || []).map(cat => {
        const meta = CATEGORY_META[cat];
        if (!meta) return '';
        return `<span class="message-category-badge ${meta.cls}"><i class="fas ${meta.icon}"></i>${meta.label}</span>`;
    }).join('');
}

/** 构建消息气泡内的引用块（QQ 风格：发送者 + 内容预览，支持多条） */
function buildQuoteBlock(quotes) {
    const wrap = document.createElement('div');
    wrap.className = 'message-quote';
    const header = document.createElement('div');
    header.className = 'message-quote-header';
    header.innerHTML = `<i class="fas fa-quote-left"></i> 引用 ${quotes.length} 条消息`;
    wrap.appendChild(header);
    quotes.forEach(quoted => {
        const item = document.createElement('div');
        item.className = 'message-quote-item';
        const sender = document.createElement('span');
        sender.className = 'message-quote-sender';
        // 快照里的 sender 由发送端按实际发言人写入（琉璃不能显示成月华）；
        // 旧快照没有可靠 sender 时，再用正文前缀兜底解析。
        sender.textContent = resolveIdentity(quoted).name;
        const text = document.createElement('span');
        text.className = 'message-quote-text';
        let preview = quoted.text
            ? '[语音] ' + quoted.text
            : window.LunarShared.avatar.stripDisplayPrefix(quoted.content || '', quoted.role);
        preview = String(preview).replace(/\s+/g, ' ').trim();
        if (!preview) preview = quoted.categories && quoted.categories.includes('image') ? '[图片]' : '[消息]';
        text.textContent = preview.length > 120 ? preview.slice(0, 120) + '…' : preview;
        item.appendChild(sender);
        item.appendChild(text);
        if (quoted.id) {
            item.title = '点击定位到被引用的消息';
            item.addEventListener('click', () => {
                if (typeof jumpToMessage === 'function') jumpToMessage(quoted.id);
            });
        }
        wrap.appendChild(item);
    });
    return wrap;
}

/** 仅用于前端展示：剥掉正文里的 `[群聊: X][用户: 名字]:` 与旧式「月华：」「琉璃：」前缀 */
function stripUserPrefix(text, role) {
    return window.LunarShared.avatar.stripDisplayPrefix(text, role);
}

function computeSearchText(msg) {
    const parts = [];
    if (msg.sender) parts.push(msg.sender);
    if (msg.content) parts.push(stripUserPrefix(msg.content, msg.role));
    if (msg.imageLabel) parts.push(msg.imageLabel);
    if (msg.musicTitle) parts.push(msg.musicTitle);
    if (msg.musicSummary) parts.push(msg.musicSummary);
    if (msg.attachments && msg.attachments.length) {
        msg.attachments.forEach(att => { if (att.label) parts.push(att.label); });
    }
    return parts.join(' ').toLowerCase();
}

/**
 * 解析消息发言者：群内固定成员（月华 / 琉璃）与 QQ 外部用户分开处理
 * 外部用户的正文前缀 `[群聊: X][用户: Y]:` 由前端拆出，正文只显示实际内容。
 */
function resolveIdentity(msg) {
    if (!window.LunarShared || !window.LunarShared.avatar) {
        return {
            name: msg.role === 'user' ? (msg.sender || backendUserName) : ASSISTANT_NAME,
            avatar: '',
            sourceGroup: '',
            kind: msg.role === 'user' ? 'self' : 'lunar',
            content: msg.content || ''
        };
    }
    const identity = window.LunarShared.avatar.resolveMessageIdentity(msg, backendUserName || '我');
    identity.content = window.LunarShared.avatar.parseSenderPrefix(msg).content;
    return identity;
}

/** 乐观渲染的发送状态行（发送中 / 发送失败 + 重试） */
function buildMessageStatus(msg) {
    if (msg.status !== 'sending' && msg.status !== 'failed') return null;
    const line = document.createElement('div');
    line.className = 'message-status' + (msg.status === 'failed' ? ' is-failed' : '');
    const icon = document.createElement('i');
    icon.className = 'fas ' + (msg.status === 'failed' ? 'fa-circle-exclamation' : 'fa-clock');
    const text = document.createElement('span');
    text.textContent = msg.status === 'failed' ? '发送失败' : '发送中…';
    line.appendChild(icon);
    line.appendChild(text);
    if (msg.status === 'failed') {
        const retry = document.createElement('button');
        retry.type = 'button';
        retry.className = 'message-retry';
        retry.textContent = '重试';
        retry.addEventListener('click', () => {
            if (typeof retryMessage === 'function') retryMessage(msg.id);
        });
        line.appendChild(retry);
    }
    return line;
}

/** 判断一条消息是否为生活事件场景气泡 */
function isEventMessage(msg) {
    if (!msg) return false;
    if (msg.role === 'event') return true;
    return Array.isArray(msg.categories) && msg.categories.includes('life_event');
}

/** 构建生活事件场景气泡：居中虚线边框，无头像、无名称行，与常规消息明显区分 */
function buildEventBubbleElement(msg) {
    const el = document.createElement('div');
    el.className = 'message event-message';
    if (msg.id) el.dataset.id = msg.id;
    el.dataset.categories = 'life_event';
    el.dataset.searchText = computeSearchText(msg);

    const wrap = document.createElement('div');
    wrap.className = 'event-bubble-wrap';

    const bubble = document.createElement('div');
    bubble.className = 'event-bubble';

    const caption = document.createElement('div');
    caption.className = 'event-bubble-caption';
    const timeText = msg.timestamp
        ? new Date(msg.timestamp).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
        : getTimeString();
    caption.textContent = `生活片段 · ${timeText}`;
    bubble.appendChild(caption);

    const body = document.createElement('div');
    body.className = 'event-bubble-content';
    body.textContent = msg.content || '';
    bubble.appendChild(body);

    wrap.appendChild(bubble);
    el.appendChild(wrap);

    if (window.LunarShared && window.LunarShared.messageGestures) {
        window.LunarShared.messageGestures.attachDoubleClickCopy(bubble, () => copyMessage(msg));
    }
    return { el, done: Promise.resolve(el) };
}

/** 构建消息节点但不挂载（供首次渲染与就地替换复用） */
function buildMessageElement(msg) {
    if (isEventMessage(msg)) return buildEventBubbleElement(msg);
    const el = document.createElement('div');
    const identity = resolveIdentity(msg);
    const isUser = identity.kind === 'self';
    el.className = `message ${isUser ? 'user-message' : 'assistant-message'}`;
    if (identity.kind === 'lunar') el.classList.add('lunar-message');
    if (identity.kind === 'human') el.classList.add('human-message');
    if (identity.kind === 'crystal') el.classList.add('crystal-message');
    if (msg.id) el.dataset.id = msg.id;
    el.dataset.categories = (msg.categories || ['text']).join(',');
    el.dataset.searchText = computeSearchText(msg);
    if (typeof isMessageQuoted === 'function' && isMessageQuoted(msg.id)) el.classList.add('quote-selected');

    const displayName = identity.name;
    // 音乐消息：气泡只承载文字，音乐卡作为独立卡片挂在气泡下方
    const hasMusic = Array.isArray(msg.categories) && msg.categories.includes('music');
    if (hasMusic) el.classList.add('message-with-music');
    // 正文里的网络句柄（@V / @U）抽出来，统一渲染为可点击网页卡片
    const parsed = window.LunarShared.messageView.splitResourceCards(identity.content || '');

    // QQNT 消息行：头像 + 内容列（内容列内再放名称行、气泡、音乐卡）
    const avatar = document.createElement('img');
    avatar.className = 'msg-avatar qq-avatar';
    avatar.alt = displayName;
    avatar.src = identity.avatar;
    // 群成员头像：点击或长按直接把「@月华 / @琉璃」写进输入框
    if (identity.kind === 'lunar' || identity.kind === 'crystal') {
        avatar.classList.add('is-mentionable');
        avatar.title = `点击或长按点名 ${displayName}`;
        const mention = () => {
            if (window.LunarShared && window.LunarShared.mentions) {
                window.LunarShared.mentions.insertMention(messageInput, displayName);
            }
        };
        avatar.addEventListener('click', mention);
        // 触屏与鼠标右键都按「长按」处理：不弹系统菜单，直接点名
        avatar.addEventListener('contextmenu', event => {
            event.preventDefault();
            mention();
        });
    }
    const main = document.createElement('div');
    main.className = 'message-main';

    const bubble = document.createElement('div');
    bubble.className = 'message-bubble';
    const host = bubble;

    // 来源群聊标注：只对 QQ 适配器转入的外部用户显示
    const sourceChip = identity.sourceGroup
        ? `<span class="header-source" title="来自 QQ 群聊：${escapeHtml(identity.sourceGroup)}"><i class="fas fa-comments"></i>${escapeHtml(identity.sourceGroup)}</span>`
        : '';

    const header = document.createElement('div');
    header.className = 'message-header';
    header.innerHTML = `
        <span class="header-name">${escapeHtml(displayName)}</span>
        ${sourceChip}
        ${buildCategoryBadges(msg.categories)}
        <span class="header-time">${msg.timestamp ? new Date(msg.timestamp).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }) : getTimeString()}</span>
    `;
    main.appendChild(header);

    // 引用块（被引用消息快照，支持多条）
    if (msg.quotes && msg.quotes.length) host.appendChild(buildQuoteBlock(msg.quotes));

    // 图片块
    if (msg.imageSrc) host.appendChild(buildImageBlock(msg));

    // 视频块
    if (msg.videoSrc) host.appendChild(buildVideoBlock(msg));

    // 音频文件块
    if (msg.audioSrc) host.appendChild(buildAudioFileBlock(msg));

    // 文本内容容器（共享文本块，正文稍后由 fillUserMessageContent / fillMarkdownContent 填充）
    const contentDiv = window.LunarShared.messageView.buildTextBlock('', {
        className: 'markdown-content',
        render: false
    });
    host.appendChild(contentDiv);

    // 网络句柄卡片（标题 / 站点 / 摘要由共享卡片向资源解析接口查询）
    if (parsed.handles.length) {
        const list = document.createElement('div');
        list.className = 'resource-card-list';
        parsed.handles.forEach(handle => {
            list.appendChild(window.LunarShared.messageView.buildResourceCard(handle, { pending: !!msg.pending }));
        });
        host.appendChild(list);
    }

    // 资源收录引用图标（按钮）：点击把句柄载入输入框
    if (msg.fileRef) host.appendChild(buildFileRefBlock(msg.fileRef, msg.fileLabel));

    // 多附件（用户拖入的图片/视频/音频）
    if (msg.attachments && msg.attachments.length) {
        msg.attachments.forEach(att => {
            const block = buildAttachmentBlock(att);
            if (block) host.appendChild(block);
        });
    }

    // 语音重播按钮（音乐消息的 audio 是演奏音频地址，由音乐卡片自行播放）
    if (msg.audio && !hasMusic) host.appendChild(buildAudioReplay(msg));

    // 音乐卡片挂在气泡下方，同属一个消息块但视觉独立
    main.appendChild(bubble);
    if (hasMusic) {
        const card = buildMusicCard(msg);
        if (card) main.appendChild(card);
    }

    // 乐观渲染的发送状态：本地已渲染但服务端尚未确认时显示
    const statusLine = buildMessageStatus(msg);
    if (statusLine) main.appendChild(statusLine);

    el.appendChild(avatar);
    el.appendChild(main);

    // 消息手势：右拖触发 / 取消引用，双击气泡复制正文
    const gestures = window.LunarShared.messageGestures;
    gestures.attachSwipeQuote(el, main, { onQuote: () => toggleQuoteMessage(msg) });
    gestures.attachDoubleClickCopy(bubble, () => copyMessage(msg));

    // 用户消息：文件引用渲染为可点击按钮，其余文本按 Markdown 渲染（展示时隐藏群聊/发送者前缀）
    let done = Promise.resolve(el);
    if (isUser && parsed.text) done = fillUserMessageContent(el, parsed.text);
    // 助手消息：正文已被服务端置换为句柄 + 文件名，连同收录图标一起展示
    else if (parsed.text) done = fillMarkdownContent(el, parsed.text);
    // 音乐消息后端不带正文，补一行说明文字，保持气泡的普通消息形态
    else if (hasMusic && !parsed.handles.length) {
        const line = document.createElement('div');
        line.className = 'music-message-line';
        line.textContent = `为你放一首《${msg.musicTitle || '月华演奏曲'}》`;
        contentDiv.appendChild(line);
    }
    return { el, done };
}

function renderMessageElement(msg) {
    const { el, done } = buildMessageElement(msg);
    messageArea.appendChild(el);
    return done;
}

/** 就地把旧节点替换为新节点（发送状态变化 / 临时记录被正式记录替换） */
function replaceMessageElement(oldId, msg) {
    const old = messageArea.querySelector(`.message[data-id="${oldId}"]`);
    const { el, done } = buildMessageElement(msg);
    if (old) old.replaceWith(el);
    else messageArea.appendChild(el);
    return done;
}
