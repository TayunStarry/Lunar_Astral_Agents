// ============================================================
//  星月智能 · 主控端 — 事件委托 / 清理 / 初始化入口
// ============================================================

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
async function init() {
    // 共享层缺失时由守卫渲染可见错误层并中止初始化，避免半死状态
    if (!(await window.waitForLunarShared())) return;
    loadTheme();
    setupThemeToggle();
    await initUserName();
    setupTabEvents();
    setupSearchEvents();
    setupDragEvents();
    setupInputEvents();
    setupVoiceInput();
    setupQuoteEvents();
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
