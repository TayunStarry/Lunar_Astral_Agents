// ============================================================
//  星月智能 · 消息终端 — 主题切换 / 语音自动播放开关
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

// ---------- 语音自动播放开关 ----------
function loadVoiceAutoPlay() {
    autoPlayVoice = localStorage.getItem('message_terminal_autoplay') !== 'off';
    updateVoiceToggleUI();
}

function toggleVoiceAutoPlay() {
    autoPlayVoice = !autoPlayVoice;
    localStorage.setItem('message_terminal_autoplay', autoPlayVoice ? 'on' : 'off');
    updateVoiceToggleUI();
    if (!autoPlayVoice) AudioQueue.stop();
}

function updateVoiceToggleUI() {
    voiceToggleBtn.classList.toggle('active', autoPlayVoice);
    voiceToggleBtn.setAttribute('aria-pressed', autoPlayVoice ? 'true' : 'false');
    voiceToggleBtn.title = autoPlayVoice ? '自动播放语音：开' : '自动播放语音：关';
    const icon = voiceToggleBtn.querySelector('i');
    if (icon) icon.className = autoPlayVoice ? 'fas fa-volume-up' : 'fas fa-volume-mute';
}

function setupVoiceToggle() {
    voiceToggleBtn.addEventListener('click', toggleVoiceAutoPlay);
}

// ---------- 用户名（浏览器缓存，共享层适配） ----------
// 称呼的编辑入口已统一到头像弹窗；这里只读取缓存并在弹窗保存后同步。
const desktopUserName = window.LunarShared ? new window.LunarShared.UserName() : null;

// 称呼写入后端用户档案：桌面悬浮窗用它构造消息前缀，切换用户后必须立即跟随。
function syncUserProfile(name) {
    if (!name) return;
    fetch('/config/write/user_profile', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
            version: 1,
            name,
            updated_at: Math.floor(Date.now() / 1000),
        }),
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

// 构造发送给月华的用户名前缀，与 QQ 适配器的入站格式一致
function buildUserNamePrefix() {
    return desktopUserName ? desktopUserName.prefix() : '';
}

// ---------- 角色渲染器（共享层适配） ----------
// 从 config/general.yaml 的 system.character_renderer 读取；
// 非法或未定义时默认 atlas（精灵图引擎）
async function loadCharacterRenderer() {
    characterRenderer = await window.LunarShared.renderer.loadRendererChoice();
}

// ---------- 人物引擎选择（设置面板按钮组，仅展示可用引擎） ----------
const RENDERER_ICONS = {
    atlas: 'fa-user-astronaut',
    bedrock: 'fa-cube',
    live2d: 'fa-person',
    gif: 'fa-film'
};

/** 读取本机可用引擎；接口不可用时回退精灵图 */
async function loadRendererOptions() {
    try {
        const res = await fetch('/renderer/options', { cache: 'no-store' });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const data = await res.json();
        const list = Array.isArray(data.renderers)
            ? data.renderers.filter(item => item && item.id && item.label)
            : [];
        return list.length ? list : [{ id: 'atlas', label: '精灵图' }];
    } catch {
        return [{ id: 'atlas', label: '精灵图' }];
    }
}

function renderRendererChoices(buttons) {
    buttons.forEach(btn => {
        const active = btn.dataset.renderer === characterRenderer;
        btn.classList.toggle('active', active);
        btn.setAttribute('aria-checked', active ? 'true' : 'false');
    });
}

async function selectRenderer(id, buttons) {
    if (!window.LunarShared || id === characterRenderer) return;
    const renderer = window.LunarShared.renderer;
    if (!renderer.RENDERERS.includes(id)) return;
    buttons.forEach(btn => { btn.disabled = true; });
    try {
        await renderer.saveRendererChoice(id);
        characterRenderer = id;
        renderRendererChoices(buttons);
        setupRendererFrame();
        showToast('人物引擎已切换', 'success');
    } catch (err) {
        renderRendererChoices(buttons);
        showToast(`切换失败：${(err && err.message) || err}`, 'error');
    } finally {
        buttons.forEach(btn => { btn.disabled = false; });
    }
}

async function setupRendererChoices() {
    const container = document.getElementById('rendererChoices');
    if (!container || !window.LunarShared) return;
    const options = await loadRendererOptions();

    // 当前引擎已不可用（模型被移除）：回退精灵图并写回配置
    if (!options.some(option => option.id === characterRenderer)) {
        characterRenderer = 'atlas';
        try {
            await window.LunarShared.renderer.saveRendererChoice('atlas');
        } catch {
            // 写回失败时仍按精灵图渲染
        }
    }

    container.innerHTML = '';
    const buttons = options.map(option => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'settings-seg-item';
        btn.dataset.renderer = option.id;
        btn.setAttribute('role', 'radio');
        btn.innerHTML = `<i class="fas ${RENDERER_ICONS[option.id] || 'fa-user-astronaut'}"></i><span></span>`;
        btn.querySelector('span').textContent = option.label;
        btn.addEventListener('click', () => selectRenderer(option.id, buttons));
        container.appendChild(btn);
        return btn;
    });
    renderRendererChoices(buttons);
}
