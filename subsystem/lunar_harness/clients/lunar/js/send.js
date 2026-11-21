// ============================================================
//  星月智能 · 消息终端 — 消息发送与输入事件
// ============================================================

// ---------- 消息发送（共享层适配） ----------
function sendMessages(payload) {
    return window.LunarShared.api.sendMessages(payload);
}

function setSendingState(sending) {
    isSending = sending;
    if (sendButton) {
        sendButton.disabled = sending;
        sendButton.innerHTML = sending ? '<i class="fas fa-spinner fa-pulse"></i>' : '<i class="fas fa-paper-plane"></i>';
    }
}

/** 待发送附件的本地即时预览（blob URL，不等待上传） */
function buildOptimisticAttachments(files) {
    return files.map(pf => {
        // 图片/视频的标签与后端缓存一致，统一显示类型名，不显示本地文件名
        if (pf.type === 'image' || pf.type === 'video') {
            return {
                type: pf.type,
                src: URL.createObjectURL(pf.file),
                label: pf.type === 'image' ? '图片' : '视频'
            };
        }
        if (pf.type === 'audio') {
            return {
                type: pf.type,
                src: URL.createObjectURL(pf.file),
                label: pf.name
            };
        }
        return { type: 'file', label: pf.name, size: formatFileSize(pf.file.size) };
    });
}

/** 即时回显用的分类集合（与后端信封类型无关，仅用于前端标签与筛选） */
function optimisticCategories(text, refCount, files) {
    const set = new Set();
    if (text) set.add('text');
    if (refCount) set.add('file');
    files.forEach(pf => {
        if (pf.type === 'image' || pf.type === 'video') set.add('image');
        else if (pf.type === 'audio') set.add('voice');
        else set.add('file');
    });
    if (!set.size) set.add('text');
    return Array.from(set);
}

async function handleSend() {
    if (isSending) return;
    const text = messageInput.value.trim();
    const hasPending = pendingFiles.length > 0;
    if (!text && referencedFiles.length === 0 && !hasPending) return;

    // ---- 1. 先本地即时回显：不等待上传与网络 ----
    // 临时记录用 clientId 标识；服务端回执成功后就地去掉“发送中”，
    // 拿到正式记录后按 clientId 替换，刷新与否都不影响可见性。
    const clientId = generateId();
    const filesSnapshot = pendingFiles.slice();
    const refsSnapshot = referencedFiles.slice();
    const quoteSnapshots = quotedMessages.map(quoteSnapshotOfMessage);
    const quoteBlock = buildQuoteContentBlock();
    const handleRefs = refsSnapshot
        .map(id => String(id).trim().replace(/^[#@]/, ''))
        .filter(Boolean);
    const refText = [...new Set(handleRefs)].map(id => `@${id}`).join(' ');
    const userText = text ? (refText ? refText + ' ' : '') + text : refText;

    const localMessage = {
        id: clientId,
        clientId,
        status: 'sending',
        role: 'user',
        categories: optimisticCategories(text, refsSnapshot.length, filesSnapshot),
        content: userText,
        attachments: filesSnapshot.length ? buildOptimisticAttachments(filesSnapshot) : undefined,
        quotes: quoteSnapshots.length ? quoteSnapshots : undefined,
        timestamp: Date.now()
    };
    addMessage(localMessage);

    // 输入区立即清空，避免同一内容被重复提交；失败时气泡保留并可重试
    messageInput.value = '';
    autoResizeTextarea();
    clearPendingFiles();
    referencedFiles = [];
    renderFileRefChips();
    clearQuotedMessages();
    setSendingState(true);

    try {
        const envelopes = [];          // 内容信封（六类：图片/动图/视频/音频/文件/网页）
        for (const pf of filesSnapshot) {
            const category = pf.type;
            switch (category) {
                // 多模态消息 -> 图片
                case 'image':
                    try {
                        const fileUrl = await saveFile(pf.file);
                        envelopes.push(await window.LunarShared.media.imageEnvelope(pf.file, fileUrl));
                    }
                    catch (err) { showToast(`无法上传 ${pf.name}`, 'error'); }
                    break;
                // 多模态消息 -> 视频（句柄由服务端入库后生成，不在正文写占位符）
                case 'video':
                    try {
                        const fileUrl = await saveFile(pf.file);
                        envelopes.push(window.LunarShared.media.videoEnvelope(pf.file, fileUrl));
                    }
                    catch (err) { showToast(`无法上传 ${pf.name}`, 'error'); }
                    break;
                // 多模态消息 -> 语音/音频（统一内联下发，服务端转写，不落盘）
                case 'audio':
                    try {
                        const base64Data = await fileToRawBase64(pf.file);
                        const format = getAudioFormat(pf.file);
                        envelopes.push(window.LunarShared.media.audioEnvelope(pf.file, base64Data, format));
                    }
                    catch (err) { showToast(`无法读取音频 ${pf.name}`, 'error'); }
                    break;
                // 文本 / 其他文件 -> file 信封（服务端按内容哈希去重并生成句柄）
                case 'text':
                default:
                    try {
                        const fileUrl = await saveFile(pf.file);
                        envelopes.push(window.LunarShared.media.fileEnvelope(pf.file, fileUrl));
                    }
                    catch (err) {
                        // 上传失败时退回文本，至少让月华知道用户带了什么文件
                        envelopes.push({ type: 'text', text: `${pf.name}（${formatFileSize(pf.file.size)}）` });
                    }
                    break;
            }
        }
        // 输入框里的 URL 由前端抽成 webpage 信封，正文保持纯文本
        const textSplit = await window.LunarShared.media.extractWebpageEnvelopes(text);
        envelopes.push(...textSplit.envelopes);

        // ---- 2. 组装引用与主用户文本（一次导入/引用只显示一个气泡）----
        const backendText = textSplit.text ? (refText ? refText + ' ' : '') + textSplit.text : refText;
        // 发送给月华的主文本带 QQ 适配器同款用户名前缀；本地展示仍用不带前缀的 userText
        const payloadText = backendText ? buildUserNamePrefix() + backendText : backendText;
        const sendPayload = [];
        if (userText || envelopes.length || quoteBlock) {
            const blocks = [];
            if (quoteBlock) blocks.push(quoteBlock);
            if (payloadText) blocks.push({ type: 'text', text: payloadText });
            blocks.push(...envelopes);
            sendPayload.push({
                role: 'user',
                id: clientId,
                content: envelopes.length ? blocks : (quoteBlock ? blocks : payloadText)
            });
        }
        localMessage.payload = sendPayload;

        // ---- 3. 推送后端：回执只决定状态，不影响已渲染的气泡 ----
        if (backendConnected) {
            if (sendPayload.length) {
                const result = await sendMessages(sendPayload);
                applyAudioHandlesToMessage(clientId, result && result.handles);
                markMessageSent(clientId);
            } else {
                markMessageSent(clientId);
            }
        } else {
            markMessageSent(clientId);
            showToast('离线模式：内容仅本地渲染', 'info');
        }
    } catch (err) {
        markMessageFailed(clientId, err && err.message);
        showToast('发送失败：' + ((err && err.message) || err), 'error');
    } finally {
        messageInput.focus();
        setSendingState(false);
    }
}

function autoResizeTextarea() {
    messageInput.style.height = 'auto';
    messageInput.style.height = Math.min(messageInput.scrollHeight, 200) + 'px';
}

function setupInputEvents() {
    messageInput.addEventListener('input', autoResizeTextarea);
    messageInput.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.shiftKey) {
            e.preventDefault();
            handleSend();
        }
    });
    sendButton.addEventListener('click', handleSend);
    attachBtn.addEventListener('click', () => fileInput.click());
    fileInput.addEventListener('change', (e) => {
        const files = e.target.files;
        if (files && files.length) addPendingFiles(Array.from(files));
        fileInput.value = '';
    });
}
