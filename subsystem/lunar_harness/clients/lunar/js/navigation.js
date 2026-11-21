// ============================================================
//  星月智能 · 前端群聊 — 用户发言跳转 / 滚动控制 / 人物渲染开关
// ============================================================

// ---------- 用户发言跳转 ----------
function summarizeUserMessage(msg) {
    if (msg.content && msg.content.trim()) {
        const text = stripUserPrefix(msg.content, msg.role).replace(/\s+/g, ' ').trim();
        return text.length > 30 ? text.slice(0, 30) + '…' : text;
    }
    if (msg.attachments && msg.attachments.length) {
        const imgCount = msg.attachments.filter(a => a.type === 'image').length;
        if (imgCount) return `[图片 ×${imgCount}]`;
        return '[附件]';
    }
    if (msg.imageSrc) return '[图片]';
    return '[无文本]';
}

function renderUserJumpList() {
    if (!userJumpList) return;
    userJumpList.innerHTML = '';
    const userMsgs = messages.filter(m => m && m.role === 'user');
    if (!userMsgs.length) {
        userJumpList.innerHTML = '<div class="user-jump-empty">暂无用户发言</div>';
        return;
    }
    userMsgs.forEach((m, index) => {
        const item = document.createElement('button');
        item.className = 'user-jump-item';
        const time = m.timestamp
            ? new Date(m.timestamp).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
            : '';
        item.innerHTML = `<span class="user-jump-time">${escapeHtml(time)}</span><span class="user-jump-summary">${escapeHtml(summarizeUserMessage(m))}</span>`;
        item.addEventListener('click', () => {
            setSettingsOpen(false);
            jumpToMessage(m.id, index);
            if (userJumpPanel) userJumpPanel.hidden = true;
            jumpUserBtn?.classList.remove('active');
        });
        userJumpList.appendChild(item);
    });
}

/**
 * 定位并滚动到目标消息。
 * 优先按 id 精确匹配；历史记录缺少 id 时退回按用户发言序号定位；
 * 被分类 / 搜索过滤隐藏的消息会临时显示，保证目标可见。
 */
function jumpToMessage(id, userIndex) {
    let el = id ? messageArea.querySelector(`.message[data-id="${id}"]`) : null;
    if (!el && typeof userIndex === 'number') {
        const userEls = Array.from(messageArea.querySelectorAll('.message.user-message'));
        el = userEls[userIndex] || null;
    }
    if (!el) return;
    el.style.display = '';
    el.scrollIntoView({ block: 'start', behavior: 'smooth' });
    flashMessageBorder(el);
}

// 边框闪烁（直接操作气泡 box-shadow，不触发消息入场动画，避免气泡跳动）
function flashMessageBorder(el) {
    const target = el.querySelector('.message-bubble') || el;
    if (el._flashTimer) {
        clearInterval(el._flashTimer);
        el._flashTimer = null;
    }
    let on = true;
    let count = 0;
    target.style.boxShadow = '0 0 0 2px var(--qq-accent-line)';
    el._flashTimer = setInterval(() => {
        on = !on;
        count++;
        target.style.boxShadow = on ? '0 0 0 2px var(--qq-accent-line)' : '0 0 0 0 transparent';
        if (count >= 6) {
            clearInterval(el._flashTimer);
            el._flashTimer = null;
            target.style.boxShadow = '';
        }
    }, 220);
}

/** 同步用户发言数量与按钮禁用态；列表展开时就地刷新 */
function updateUserJumpState() {
    const count = messages.filter(m => m && m.role === 'user').length;
    if (jumpUserCount) jumpUserCount.textContent = String(count);
    if (jumpUserBtn) {
        jumpUserBtn.disabled = count === 0;
        jumpUserBtn.title = count ? '跳转到用户发言' : '暂无用户发言';
    }
    if (userJumpPanel && !userJumpPanel.hidden) renderUserJumpList();
}

function toggleUserJumpPanel() {
    if (!userJumpPanel) return;
    if (userJumpPanel.hidden) {
        renderUserJumpList();
        userJumpPanel.hidden = false;
        if (jumpUserBtn) jumpUserBtn.classList.add('active');
    } else {
        userJumpPanel.hidden = true;
        if (jumpUserBtn) jumpUserBtn.classList.remove('active');
    }
}

function setupScrollControls() {
    scrollTopBtn.addEventListener('click', () => scrollToTop(true));
    scrollBottomBtn.addEventListener('click', () => scrollToBottom(true));
    jumpUserBtn.addEventListener('click', toggleUserJumpPanel);
}

// ---------- 人物渲染浮层：覆盖在消息之上，不占消息区布局 ----------
const RENDERER_FLOAT_POS_KEY = 'lunar.renderer_float_pos';

/** 浮层拖动后允许贴边的最小留白（避免完全贴死视口边缘） */
const RENDERER_FLOAT_MARGIN = 8;

/** 把浮层位置夹在视口内 */
function clampRendererFloatPos(panel, left, top) {
    const margin = RENDERER_FLOAT_MARGIN;
    const maxLeft = Math.max(margin, window.innerWidth - panel.offsetWidth - margin);
    const maxTop = Math.max(margin, window.innerHeight - panel.offsetHeight - margin);
    return {
        left: Math.min(Math.max(left, margin), maxLeft),
        top: Math.min(Math.max(top, margin), maxTop),
    };
}

/** 应用浮层位置；persist 为真时写入本地记录（拖动结束、窗口缩放共用） */
function applyRendererFloatPos(panel, left, top, persist) {
    const pos = clampRendererFloatPos(panel, left, top);
    panel.style.left = `${pos.left}px`;
    panel.style.top = `${pos.top}px`;
    if (persist) localStorage.setItem(RENDERER_FLOAT_POS_KEY, JSON.stringify(pos));
    return pos;
}

/** 恢复上次拖动后的位置；无记录时沿用样式表里的默认位置 */
function restoreRendererFloatPos(panel) {
    let saved = null;
    try {
        saved = JSON.parse(localStorage.getItem(RENDERER_FLOAT_POS_KEY) || 'null');
    } catch {
        saved = null;
    }
    if (saved && Number.isFinite(saved.left) && Number.isFinite(saved.top)) {
        applyRendererFloatPos(panel, saved.left, saved.top, false);
    }
}

// ---------- 人物引擎驱动的浮层行走 ----------
const RENDERER_WALK_SOURCE = 'lunar-atlas-engine';
const RENDERER_WALK_REPLY_SOURCE = 'lunar-atlas-host';

let rendererWalkRaf = null;

/** 停下引擎发起的自动位移（用户拖动时优先让位给手动操作） */
function cancelRendererWalk() {
    if (rendererWalkRaf) cancelAnimationFrame(rendererWalkRaf);
    rendererWalkRaf = null;
}

function rendererMessageTarget() {
    return window.location.origin && window.location.origin !== 'null'
        ? window.location.origin
        : '*';
}

/** 向画面引擎发送宿主事件（精灵引擎用它切换手动拖拽时的 lifted 贴图） */
function postRendererEngineMessage(message) {
    const frame = document.getElementById('rendererFrame');
    if (!frame || !frame.contentWindow) return;
    frame.contentWindow.postMessage({
        source: RENDERER_WALK_REPLY_SOURCE,
        ...message,
    }, rendererMessageTarget());
}

/** 按引擎给的位移量平滑移动浮层；结束位置写入本地记录 */
function moveRendererFloat(panel, dx, dy, durationMs) {
    cancelRendererWalk();
    if (!panel || panel.hidden || !Number.isFinite(dx) || !Number.isFinite(dy)) return;
    const rect = panel.getBoundingClientRect();
    if (!rect.width || !rect.height) return;

    const target = clampRendererFloatPos(panel, rect.left + dx, rect.top + dy);
    const fromLeft = rect.left;
    const fromTop = rect.top;

    if (!(durationMs > 0)) {
        applyRendererFloatPos(panel, target.left, target.top, true);
        return;
    }

    const startedAt = performance.now();
    const step = now => {
        const t = Math.min(1, (now - startedAt) / durationMs);
        panel.style.left = `${fromLeft + (target.left - fromLeft) * t}px`;
        panel.style.top = `${fromTop + (target.top - fromTop) * t}px`;
        if (t < 1) {
            rendererWalkRaf = requestAnimationFrame(step);
        } else {
            rendererWalkRaf = null;
            applyRendererFloatPos(panel, target.left, target.top, true);
        }
    };
    rendererWalkRaf = requestAnimationFrame(step);
}

/** 引擎 ↔ 浮层桥：几何查询与行走位移 */
function setupRendererWalkBridge() {
    const frame = document.getElementById('rendererFrame');
    if (!frame) return;

    window.addEventListener('message', event => {
        const data = event.data;
        if (!data || data.source !== RENDERER_WALK_SOURCE) return;
        if (!frame.contentWindow || event.source !== frame.contentWindow) return;

        const panel = document.getElementById('rendererFloat');
        if (!panel) return;

        if (data.type === 'geometry_request') {
            const rect = panel.getBoundingClientRect();
            frame.contentWindow.postMessage({
                source: RENDERER_WALK_REPLY_SOURCE,
                type: 'geometry',
                id: data.id,
                rect: {
                    left: rect.left,
                    top: rect.top,
                    width: rect.width,
                    height: rect.height,
                },
                viewport: { width: window.innerWidth, height: window.innerHeight },
                margin: RENDERER_FLOAT_MARGIN,
            }, rendererMessageTarget());
            return;
        }

        if (data.type === 'walk') {
            moveRendererFloat(panel, Number(data.dx), Number(data.dy), Number(data.durationMs));
            return;
        }

        if (data.type === 'walk_cancel') {
            // 人物进入其它状态：浮层停在当前进度，不再继续走
            cancelRendererWalk();
        }
    });
}

/** 整块拖动：透明拖拽层用指针捕获，拖动中经过 iframe 也不会丢事件 */
function setupRendererFloatDrag(panel) {
    const handle = panel.querySelector('.renderer-float-drag');
    if (!handle) return;
    let drag = null;

    handle.addEventListener('pointerdown', event => {
        if (event.button !== 0) return;
        // 手动拖动优先：立即接管引擎正在进行的自动位移
        cancelRendererWalk();
        const rect = panel.getBoundingClientRect();
        drag = {
            pointerId: event.pointerId,
            offsetX: event.clientX - rect.left,
            offsetY: event.clientY - rect.top,
        };
        panel.classList.add('dragging');
        handle.setPointerCapture(event.pointerId);
        // 拖住人物的瞬间切到 lifted 贴图，松手后由引擎侧回到待机
        postRendererEngineMessage({ type: 'drag', active: true });
        event.preventDefault();
    });

    handle.addEventListener('pointermove', event => {
        if (!drag || event.pointerId !== drag.pointerId) return;
        applyRendererFloatPos(panel, event.clientX - drag.offsetX, event.clientY - drag.offsetY, false);
    });

    const finishDrag = event => {
        if (!drag || event.pointerId !== drag.pointerId) return;
        drag = null;
        panel.classList.remove('dragging');
        if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
        const rect = panel.getBoundingClientRect();
        applyRendererFloatPos(panel, rect.left, rect.top, true);
        postRendererEngineMessage({ type: 'drag', active: false });
    };
    handle.addEventListener('pointerup', finishDrag);
    handle.addEventListener('pointercancel', finishDrag);

    // 窗口尺寸变化后位置可能越界，重新夹回视口
    window.addEventListener('resize', () => {
        if (!panel.style.left) return;
        const rect = panel.getBoundingClientRect();
        applyRendererFloatPos(panel, rect.left, rect.top, true);
    });
}

/** 应用浮层显隐：只切换浮层自身，持久化由人物显示位置统一负责 */
function applyRendererFloat(on) {
    const panel = document.getElementById('rendererFloat');
    document.body.classList.toggle('renderer-on', on);
    if (panel) panel.hidden = !on;
}

// ---------- 人物显示位置：关闭 / 页面 / 桌面（三选一） ----------
const CHARACTER_MODE_KEY = 'lunar.character_mode';
const CHARACTER_MODES = ['off', 'page', 'desktop'];

let characterMode = 'page';

/** 桌面悬浮窗跟随选择：桌面模式打开，其余模式收起 */
function syncDesktopPet(mode) {
    const endpoint = mode === 'desktop' ? '/window/open' : '/window/close';
    fetch(endpoint, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: 'float' }),
    }).catch(() => {
        // 桌面窗口能力不可用时保持页面内显示，不打断聊天
    });
}

/** 刷新三选一按钮的选中态 */
function renderCharacterModeUI() {
    const seg = document.getElementById('characterModeSeg');
    if (!seg) return;
    seg.querySelectorAll('[data-mode]').forEach((btn) => {
        const active = btn.dataset.mode === characterMode;
        btn.classList.toggle('active', active);
        btn.setAttribute('aria-checked', active ? 'true' : 'false');
    });
}

/** 应用人物显示位置（三选一互斥） */
function applyCharacterMode(mode, options = {}) {
    characterMode = CHARACTER_MODES.includes(mode) ? mode : 'page';
    localStorage.setItem(CHARACTER_MODE_KEY, characterMode);
    applyRendererFloat(characterMode === 'page');
    renderCharacterModeUI();
    if (options.sync !== false) syncDesktopPet(characterMode);
}

function setupCharacterMode() {
    const seg = document.getElementById('characterModeSeg');
    if (seg) {
        seg.querySelectorAll('[data-mode]').forEach((btn) => {
            btn.addEventListener('click', () => applyCharacterMode(btn.dataset.mode));
        });
    }
    applyCharacterMode(localStorage.getItem(CHARACTER_MODE_KEY) || 'page');
}

function setupRendererFloat() {
    const panel = document.getElementById('rendererFloat');

    // 先恢复位置并挂上拖动，再应用显隐：位置记录与显示位置互不影响
    if (panel) {
        restoreRendererFloatPos(panel);
        setupRendererFloatDrag(panel);
    }
    setupRendererWalkBridge();
    setupCharacterMode();
}
