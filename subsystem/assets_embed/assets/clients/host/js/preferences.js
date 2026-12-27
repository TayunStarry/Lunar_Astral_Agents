// ============================================================
//  星月智能 · 主控端 — 主题切换
// ============================================================

// ---------- 主题切换 ----------
function applyThemeIcon() {
    const icon = themeToggle ? themeToggle.querySelector('i') : null;
    if (icon) icon.className = isDarkMode ? 'fas fa-sun' : 'fas fa-moon';
}

function loadTheme() {
    const saved = localStorage.getItem('message_terminal_theme');
    if (saved === 'dark') {
        isDarkMode = true;
        document.body.classList.add('dark-mode');
    }
    applyThemeIcon();
}

function toggleTheme() {
    isDarkMode = !isDarkMode;
    document.body.classList.toggle('dark-mode', isDarkMode);
    applyThemeIcon();
    localStorage.setItem('message_terminal_theme', isDarkMode ? 'dark' : 'light');
    mermaidInitialized = false;
    initMermaid();
}

function setupThemeToggle() {
    themeToggle.addEventListener('click', toggleTheme);
}

// ---------- 用户名（浏览器缓存，共享层适配） ----------
// 称呼的编辑入口已统一到头像弹窗；这里只读取缓存并在弹窗保存后同步。
const desktopUserName = window.LunarShared ? new window.LunarShared.UserName() : null;

// 称呼写入统一用户配置（config/user.yaml 的 profile 段）：桌面悬浮窗用它构造消息前缀，
// 切换用户后必须立即跟随；头像映射与悬浮窗尺寸都在同一文件，但由各自端点维护。
function syncUserProfile(name) {
    if (!name) return;
    fetch('/user/profile', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name }),
    }).catch(() => {
        // 档案写入失败不影响聊天：悬浮窗沿用上一次成功写入的称呼
    });
}

// 已有缓存直接使用；未设置时回落到默认称呼。
function initUserName() {
    if (!desktopUserName) return Promise.resolve();
    return desktopUserName.init().then(name => {
        backendUserName = name;
        syncUserProfile(name);
    });
}

// 头像弹窗内修改称呼后同步到当前会话，并写入用户档案
window.addEventListener('lunar:user-name-change', event => {
    const name = event.detail && event.detail.name;
    if (!name) return;
    backendUserName = name;
    syncUserProfile(name);
});

// 构造发送给月华的用户名前缀，与 QQ 适配器的入站格式一致；缺失或不合规时回落默认用户名
function buildUserNamePrefix() {
    if (desktopUserName) return desktopUserName.prefix();
    const name = window.LunarShared && window.LunarShared.username
        ? window.LunarShared.username.normalizeUserName(backendUserName)
        : DEFAULT_USER_NAME;
    return `[用户: ${name}]: `;
}

