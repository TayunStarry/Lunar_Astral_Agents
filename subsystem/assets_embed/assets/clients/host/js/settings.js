// ============================================================
//  星月智能 · 前端群聊 — 统一设置面板 / 页面开启 / 搜索条
// ============================================================

// ---------- 设置面板开关 ----------
function isSettingsOpen() {
    return !!cornerContent && cornerContent.classList.contains('open');
}

function setSettingsOpen(open) {
    if (!cornerContent) return;
    cornerContent.classList.toggle('open', open);
    const drawer = document.getElementById('settingsDrawer');
    if (drawer) drawer.setAttribute('aria-hidden', open ? 'false' : 'true');
    if (cornerToggle) cornerToggle.classList.toggle('active', open);
    document.body.classList.toggle('settings-open', open);
    if (!open && userJumpPanel) {
        userJumpPanel.hidden = true;
        jumpUserBtn?.classList.remove('active');
    }
}

function setupSettingsPanel() {
    if (!cornerContent) return;
    cornerToggle?.addEventListener('click', () => setSettingsOpen(!isSettingsOpen()));
    document.getElementById('settingsCloseBtn')?.addEventListener('click', () => setSettingsOpen(false));
    document.getElementById('settingsBackdrop')?.addEventListener('click', () => setSettingsOpen(false));
    document.addEventListener('keydown', (e) => {
        if (e.key === 'Escape' && isSettingsOpen()) setSettingsOpen(false);
    });
}

// ---------- 左侧导航：唤起后端桌面窗口（记忆库 / 数据库 / 琉璃应用 / 月华的浏览器 / 哔哩哔哩） ----------
const SURFACE_LABELS = {
    memory: '记忆库',
    database: '数据库',
    crystal: '琉璃应用',
    browser: '月华的浏览器',
    bilibili: '哔哩哔哩首页'
};

async function openSurfaceWindow(surface) {
    const label = SURFACE_LABELS[surface] || surface;
    try {
        const res = await fetch('/window/open', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ id: surface })
        });
        const result = await res.json();
        if (!res.ok || !result.success) throw new Error(result.message || '打开失败');
        showToast(`已打开${label}`, 'success');
    } catch (err) {
        showToast(`${label}打开失败：${(err && err.message) || err}`, 'error');
    }
}

function setupSurfaceButtons() {
    document.querySelectorAll('[data-surface]').forEach((btn) => {
        btn.addEventListener('click', () => openSurfaceWindow(btn.dataset.surface));
    });
}

// ---------- 左侧导航搜索按钮：展开 / 收起搜索条 ----------
function setupSearchToggle() {
    const bar = document.getElementById('chatSearchBar');
    const btn = document.getElementById('searchToggleBtn');
    if (!bar || !btn) return;
    btn.addEventListener('click', () => {
        bar.hidden = !bar.hidden;
        btn.classList.toggle('active', !bar.hidden);
        btn.setAttribute('aria-expanded', bar.hidden ? 'false' : 'true');
        if (!bar.hidden) searchInput?.focus();
    });
}

// ---------- 背景设置：随机图 / 自选图（与访客端共用） ----------
function setupBackground() {
    const shared = window.LunarShared && window.LunarShared.background;
    if (!shared) return;
    shared.applyBackground();
    shared.mountBackgroundControls(document.getElementById('backgroundPanel'));
}
