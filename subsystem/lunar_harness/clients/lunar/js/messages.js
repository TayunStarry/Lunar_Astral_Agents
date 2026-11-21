// ============================================================
//  星月智能 · 消息终端 — 消息增删 / 持久化 / 文件引用
// ============================================================

// ---------- 资源引用（阅读者智能体） ----------
/** 构建消息内可点击的资源图标块：点击将该资源句柄载入输入框 */
function buildFileRefBlock(refId, label) {
    const pill = document.createElement('div');
    pill.className = 'file-ref-pill';
    pill.title = `点击载入资源引用 ${refId}`;
    const icon = document.createElement('i');
    icon.className = 'fas fa-file-alt';
    const name = document.createElement('span');
    name.className = 'file-ref-name';
    // 展示句柄对应的文件名，悬停显示规范句柄
    name.textContent = label || resourceNameCache.get(baseResourceHandle(refId)) || refId;
    name.title = refId;
    if (!label) {
        resolveResourceName(refId).then(resolved => {
            if (resolved) name.textContent = resolved;
        });
    }
    pill.appendChild(icon);
    pill.appendChild(name);
    pill.addEventListener('click', () => addFileReference(refId));
    return pill;
}

/** 将资源句柄加入输入框（去重），并渲染图标条 */
function addFileReference(refId) {
    if (!refId) return;
    if (!referencedFiles.includes(refId)) referencedFiles.push(refId);
    renderFileRefChips();
    messageInput.focus();
}

function removeFileReference(index) {
    referencedFiles.splice(index, 1);
    renderFileRefChips();
}

/** 渲染输入框上方的文件引用图标条（输入框仍显示为文件图标） */
function renderFileRefChips() {
    fileRefChips.innerHTML = '';
    if (!referencedFiles.length) {
        fileRefChips.hidden = true;
        return;
    }
    fileRefChips.hidden = false;
    referencedFiles.forEach((refId, idx) => {
        const chip = document.createElement('div');
        chip.className = 'file-ref-chip';
        const icon = document.createElement('i');
        icon.className = 'fas fa-file-alt';
        const name = document.createElement('span');
        name.className = 'file-ref-chip-name';
        // 展示句柄对应的文件名，悬停显示规范句柄
        name.textContent = resourceNameCache.get(baseResourceHandle(refId)) || refId;
        name.title = refId;
        resolveResourceName(refId).then(resolved => {
            if (resolved) name.textContent = resolved;
        });
        const removeBtn = document.createElement('button');
        removeBtn.className = 'pending-attachment-remove';
        removeBtn.title = '移除引用';
        removeBtn.innerHTML = '<i class="fas fa-times"></i>';
        removeBtn.addEventListener('click', () => removeFileReference(idx));
        chip.appendChild(icon);
        chip.appendChild(name);
        chip.appendChild(removeBtn);
        fileRefChips.appendChild(chip);
    });
}

// ---------- 消息增删 ----------
async function copyMessage(msg) {
    let text = stripUserPrefix(msg.content, msg.role);
    if (!text && msg.imageSrc) text = msg.imageSrc;
    if (!text && msg.musicTitle) text = msg.musicTitle;
    const ok = await copyToClipboard(text);
    showToast(ok ? '已复制' : '复制失败', ok ? 'success' : 'error');
}

function addMessage(msg) {
    // 同一条消息（同一 id / clientId）只保留一个节点：
    // 服务端 user_message 广播与本地临时气泡共用同一 id，到达时就地替换
    if (msg) {
        const index = messages.findIndex(item => item && (
            (msg.id && item.id === msg.id)
            || (msg.clientId && item.clientId === msg.clientId)
        ));
        if (index >= 0) {
            const previousId = messages[index].id;
            messages[index] = msg;
            replaceMessageElement(previousId, msg);
            updateEmptyState();
            scrollToBottom(true);
            applyFilters();
            return;
        }
    }
    messages.push(msg);
    if (messages.length > MAX_CACHED_MESSAGES) {
        const removed = messages.shift();
        const oldEl = messageArea.querySelector(`.message[data-id="${removed.id}"]`);
        if (oldEl) oldEl.remove();
    }
    renderMessageElement(msg);
    updateEmptyState();
    updateUserJumpState();
    scrollToBottom(true);
    applyFilters();
    // 前端不再落盘：聊天记录由思维链写入 database/messages.json，页面刷新时统一读取
}

// ---------- 乐观渲染状态（发送中 / 失败 / 正式记录替换） ----------

function findMessage(id) {
    return messages.find(item => item && (item.id === id || item.clientId === id));
}

/** 把本地消息标记为已送达（服务端回执成功） */
function markMessageSent(id) {
    const msg = findMessage(id);
    // 已被服务端的 user_message 正式记录替换时无需再改
    if (!msg || !msg.status) return;
    delete msg.status;
    replaceMessageElement(msg.id, msg);
}

/** 把本地消息标记为发送失败：保留气泡并给出可见状态与重试入口 */
function markMessageFailed(id, reason) {
    const msg = findMessage(id);
    if (!msg) return;
    msg.status = 'failed';
    msg.failedReason = reason || '';
    replaceMessageElement(msg.id, msg);
    scrollToBottom(true);
}

/** 重试失败消息（沿用首次发送时组装的 payload） */
async function retryMessage(id) {
    const msg = findMessage(id);
    if (!msg || msg.status !== 'failed') return;
    if (!Array.isArray(msg.payload) || !msg.payload.length) {
        showToast('无法重试，请重新发送', 'warning');
        return;
    }
    msg.status = 'sending';
    replaceMessageElement(msg.id, msg);
    try {
        const result = await sendMessages(msg.payload);
        applyAudioHandlesToMessage(msg.id, result && result.handles);
        markMessageSent(msg.id);
    } catch (err) {
        markMessageFailed(msg.id, err && err.message);
        showToast('重试失败：' + ((err && err.message) || err), 'error');
    }
}

// ---------- 消息读取（仅刷新时从缓存文件同步） ----------

// 读取消息文件并解析为消息数组；缺失或无法读取/解析时返回 null
async function readMessageFile(path) {
    try {
        const res = await fetch('/file/read/' + path);
        if (!res.ok) return null;
        const parsed = await res.json();
        return Array.isArray(parsed) ? parsed.filter(m => m && typeof m === 'object') : null;
    } catch (e) {
        // 读取或解析失败：按缺失处理
        return null;
    }
}

// 加载聊天记录：读取思维链维护的缓存文件，仅保留最新 MAX_CACHED_MESSAGES 条
async function loadPersistedMessages() {
    const loaded = await readMessageFile(MESSAGE_FILE_PATH);
    if (!loaded || !loaded.length) return;
    // 超出保留上限的历史直接丢弃（仅保留最新消息）
    const official = loaded.length > MAX_CACHED_MESSAGES ? loaded.slice(-MAX_CACHED_MESSAGES) : loaded;
    // 历史记录可能缺少 id：补一个会话内稳定的合成 id，保证「跳转到用户发言」能定位
    official.forEach((msg, index) => {
        if (msg && !msg.id) msg.id = `cached-${index}-${msg.timestamp || 0}`;
    });
    // 本地尚未获得正式记录的消息按 clientId 去重后保留，避免刷新/回读时丢失或重复
    const officialClientIds = new Set(official.map(msg => msg && msg.clientId).filter(Boolean));
    const officialIds = new Set(official.map(msg => msg && msg.id).filter(Boolean));
    const localOnly = messages.filter(msg => msg
        && !(msg.clientId && officialClientIds.has(msg.clientId))
        && !(msg.id && officialIds.has(msg.id))
        && (msg.clientId || msg.status));
    messages = [...official, ...localOnly].slice(-MAX_CACHED_MESSAGES);
    messageArea.querySelectorAll('.message').forEach(el => el.remove());
    const renders = messages.map(msg => renderMessageElement(msg));
    updateEmptyState();
    updateUserJumpState();
    // 等待所有消息的 markdown/mermaid 异步渲染完成后再滚动到底部
    await Promise.all(renders);
    scrollToBottom(false);
    // 懒加载图片进入视口后异步加载会改变高度，延迟补滚确保到达真实底部
    setTimeout(() => scrollToBottom(false), 250);
    applyFilters();
}
