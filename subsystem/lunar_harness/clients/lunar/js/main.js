// ============================================================
//  星月智能 · 消息终端 — 事件委托 / 清理 / 初始化入口
// ============================================================

// ---------- 事件委托 ----------
function setupMessageAreaDelegation() {
    messageArea.addEventListener('click', (e) => {
        const summary = e.target.closest('.think-summary');
        if (summary) {
            summary.parentElement.classList.toggle('open');
        }
    });
}

// ---------- 清理 ----------
function cleanup() {
    manualClose = true;
    if (reconnectTimer) clearTimeout(reconnectTimer);
    stopVoiceListening(false);
    AudioQueue.stop();
    disconnectWebSocket();
    document.querySelectorAll('.echarts-container').forEach(c => {
        if (c._echartsInstance) c._echartsInstance.dispose();
    });
}

// ---------- 初始化 ----------
/** 渲染引擎 iframe：按配置选择精灵图引擎（lunar.atlas_engine，默认）、
 *  月岩引擎（lunar.rendering_engine）、Live2D 引擎层（lunar.live2d_engine）
 *  或 GIF 动图引擎（lunar.gif_engine）；缺省回退精灵图引擎。
 *  WsBridge 未传 ws 参数时默认连接同源 /ws，代理场景下自动走代理隧道 */
function setupRendererFrame() {
    window.LunarShared.renderer.applyRendererFrame(document.getElementById('rendererFrame'), characterRenderer);
}

async function init() {
    // 共享层缺失时由守卫渲染可见错误层并中止初始化，避免半死状态
    if (!(await window.waitForLunarShared())) return;
    loadTheme();
    setupThemeToggle();
    await initUserName();
    await loadCharacterRenderer();
    await setupRendererChoices();
    setupTabEvents();
    setupSearchEvents();
    setupDragEvents();
    setupInputEvents();
    setupVoiceInput();
    setupQuoteEvents();
    setupMessageAreaDelegation();
    setupDrawboard();
    setupCapture();
    setupScrollControls();
    setupSettingsPanel();
    setupBackground();
    setupSurfaceButtons();
    setupSearchToggle();
    setupRendererFloat();
    initUserAvatar();
    initMentions();
    setupRendererFrame();
    await ensureMarked();
    initMermaid();
    await loadPersistedMessages();
    updateUserJumpState();
    updateEmptyState();
    connectWebSocket();
    // 页面重新可见时按游标补拉一次历史；仅内存游标，不写本地缓存
    document.addEventListener('visibilitychange', () => {
        if (!document.hidden) loadPersistedMessages();
    });
    window.addEventListener('beforeunload', cleanup);
}

if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
} else {
    init();
}
