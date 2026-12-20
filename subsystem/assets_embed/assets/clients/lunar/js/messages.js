// ============================================================
//  星月智能 · 消息终端 — 消息增删 / 持久化 / 文件引用
// ============================================================

// ---------- 资源引用（阅读者智能体） ----------
/**
 * 构建消息内可点击的资源图标块：默认点击把该资源句柄载入输入框；
 * 句柄指向 HTML 文档时改用页面内嵌查看器打开（Web 端等价 WebView）。
 * 句柄 → 地址解析由 /assets/core/html-viewer.js 复用 /file/resource/resolve 完成。
 */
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
    pill.addEventListener('click', async () => {
        const viewer = window.LunarHtmlViewer;
        if (viewer && typeof viewer.openHandle === 'function') {
            const opened = await viewer.openHandle(refId, label || '');
            if (opened) return;
        }
        addFileReference(refId);
    });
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

function addMessage(msg, options = {}) {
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
        // 没有服务端稳定 id 的实时消息按内容兜底去重（重复推送 / 历史已先落库）
        if (options.fallbackDedup) {
            const key = historyMessageKey(msg);
            const timestamp = Number(msg.timestamp) || 0;
            const duplicate = messages.findIndex(item => item && key
                && historyMessageKey(item) === key
                && Math.abs((Number(item.timestamp) || 0) - timestamp) <= 120000);
            if (duplicate >= 0) {
                const previous = messages[duplicate];
                const merged = Object.assign({}, previous, msg, { id: previous.id });
                messages[duplicate] = merged;
                replaceMessageElement(previous.id, merged);
                updateEmptyState();
                scrollToBottom(true);
                applyFilters();
                return;
            }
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

// ---------- 消息读取（服务端游标增量，仅内存） ----------

/** 去重键：角色 + 发送者 + 正文 + 媒体地址（与服务端缓存对齐） */
function historyMessageKey(msg) {
    const media = msg.audio || msg.imageSrc || msg.videoSrc || msg.musicTitle || msg.fileRef || '';
    return [msg.role || '', msg.sender || '', String(msg.content || ''), String(media)].join('\u0000');
}

async function fetchChatHistory(since) {
    try {
        const res = await fetch(`/chat/history?since=${since}&limit=${MAX_CACHED_MESSAGES}`, { cache: 'no-store' });
        if (!res.ok) return null;
        const data = await res.json();
        const list = Array.isArray(data.messages)
            ? data.messages.filter(item => item && typeof item === 'object')
            : [];
        return { messages: list, latest: Number(data.latest) || 0 };
    } catch {
        // 读取失败按无增量处理，页面继续使用内存中的消息
        return null;
    }
}

/** 把服务端增量并入当前会话；返回是否有实际变化。 */
function mergeHistoryBatch(batch) {
    if (!Array.isArray(batch) || !batch.length) return false;
    let changed = false;
    batch.forEach((msg, index) => {
        if (!msg.id) msg.id = `cached-${msg.timestamp || 0}-${index}`;
        const at = messages.findIndex(item => item && (
            (item.id && item.id === msg.id)
            || (item.clientId && msg.id && item.clientId === msg.id)
            || (historyMessageKey(item) === historyMessageKey(msg)
                && Math.abs((Number(item.timestamp) || 0) - (Number(msg.timestamp) || 0)) <= 120000)
        ));
        if (at >= 0) {
            const previous = messages[at];
            const merged = Object.assign({}, previous, msg);
            // 服务端正式记录已落库，去掉本地「发送中 / 失败」状态
            if (!msg.status) delete merged.status;
            messages[at] = merged;
            // 服务端每次会带回游标边界上的那条消息，内容未变时不算变化
            if (previous.status && !merged.status) changed = true;
        } else {
            messages.push(msg);
            changed = true;
        }
    });
    if (!changed) return false;
    messages.sort((left, right) => (Number(left.timestamp) || 0) - (Number(right.timestamp) || 0));
    if (messages.length > MAX_CACHED_MESSAGES) {
        messages = messages.slice(-MAX_CACHED_MESSAGES);
    }
    return true;
}

// 加载聊天记录：按服务端游标只取新增记录；网页端不写本地持久化缓存
async function loadPersistedMessages() {
    if (historyLoading) return;
    historyLoading = true;
    try {
        const since = historyCursor;
        let page = await fetchChatHistory(since);
        if (!page) return;
        // 服务端记录被重置或时钟回退：清空游标补拉一次最新记录
        if (!page.messages.length && since > 0 && page.latest > 0 && page.latest < since) {
            historyCursor = 0;
            page = await fetchChatHistory(0);
            if (!page) return;
        }
        if (page.latest > 0) historyCursor = page.latest;
        if (!mergeHistoryBatch(page.messages)) return;

        // 用户正在翻旧记录时不强行拉回底部；本来贴着底部才跟随
        const follow = messageArea.scrollHeight - messageArea.scrollTop - messageArea.clientHeight < 32;
        messageArea.querySelectorAll('.message').forEach(el => el.remove());
        const renders = messages.map(msg => renderMessageElement(msg));
        updateEmptyState();
        updateUserJumpState();
        // 等待所有消息的 markdown/mermaid 异步渲染完成后再决定滚动位置
        await Promise.all(renders);
        if (follow) {
            scrollToBottom(false);
            // 懒加载图片进入视口后异步加载会改变高度，延迟补滚确保到达真实底部
            setTimeout(() => scrollToBottom(false), 250);
        }
        applyFilters();
    } finally {
        historyLoading = false;
    }
}
