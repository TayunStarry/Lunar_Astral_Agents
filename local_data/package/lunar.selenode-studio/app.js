// ===== 月枢统一工作室 · 入口 =====
// 编排导航、主题、统一引擎状态、请求活动与七个功能面板。

import { onActivity, studio } from './js/api.js';
import { initAsr } from './js/asr.js';
import { initChat } from './js/chat.js';
import { initEmbed } from './js/embed.js';
import { initFunctions } from './js/functions.js';
import { initImage } from './js/image.js';
import { initModels } from './js/models.js';
import { initTts } from './js/tts.js';
import { $, $$, formatClock, formatMs, showToast } from './js/shared.js';

const TABS = {
    chat: {
        title: '对话',
        desc: '统一引擎多模态推理，非流式返回；请求会排队到调度空档执行。',
        endpoint: 'POST /agent/chat/completions',
        init: initChat,
    },
    image: {
        title: '图像生成',
        desc: '文生图与图生图共用 /agent/images/generations，可调步数、CFG、采样器与重绘强度。',
        endpoint: 'POST /agent/images/generations',
        init: initImage,
    },
    tts: {
        title: '语音合成',
        desc: '统一播报链路 /broadcaster/*，按能力矩阵切换 Qwen、QwenDesign 与 OmniVoice。',
        endpoint: 'POST /broadcaster/synthesize',
        init: initTts,
    },
    asr: {
        title: '语音转写',
        desc: '把本地音频以 base64 提交给统一引擎的 ASR 槽位，返回完整转写文本。',
        endpoint: 'POST /agent/audio/transcriptions',
        init: initAsr,
    },
    embed: {
        title: '文本嵌入',
        desc: '调用统一引擎的嵌入模型，查看完整向量并计算两段文本的余弦相似度。',
        endpoint: 'POST /agent/embeddings',
        init: initEmbed,
    },
    models: {
        title: '模型管理',
        desc: '查看模型清单与槽位状态，并显式加载或卸载单个模型。',
        endpoint: 'GET /agent/models',
        init: initModels,
    },
    function: {
        title: '函数调用',
        desc: '用 JavaScript 编写工作流，导入后直接调用全部统一接口；函数可保存到本地。',
        endpoint: 'JavaScript · studio.*',
        init: initFunctions,
    },
};

const rail = $('#rail');
const workspaceTitle = $('#workspaceTitle');
const workspaceDesc = $('#workspaceDesc');
const workspaceEndpoint = $('#workspaceEndpoint');
const btnTheme = $('#btnTheme');
const btnRefresh = $('#btnRefresh');
const chipEngine = $('#chipEngine');
const chipImage = $('#chipImage');
const chipModels = $('#chipModels');
const inspectorStatus = $('#inspectorStatus');
const inspectorSlots = $('#inspectorSlots');
const activityList = $('#activityList');
const btnClearActivity = $('#btnClearActivity');

const initialized = new Set();
const activities = [];

// ===== 主题 =====
function applyTheme(dark) {
    document.body.classList.toggle('dark-mode', dark);
    const icon = btnTheme.querySelector('i');
    if (icon) icon.className = dark ? 'fas fa-sun' : 'fas fa-moon';
    localStorage.setItem('susTheme', dark ? 'dark' : 'light');
    window.dispatchEvent(new Event('resize'));
}

function initTheme() {
    const stored = localStorage.getItem('susTheme');
    applyTheme(stored === 'dark');
    btnTheme.addEventListener('click', () => {
        applyTheme(!document.body.classList.contains('dark-mode'));
    });
}

// ===== 导航 =====
function activateTab(name) {
    const config = TABS[name];
    if (!config) return;

    $$('.rail-item').forEach((item) => {
        item.classList.toggle('active', item.dataset.tab === name);
    });
    $$('.tab-panel').forEach((panel) => {
        panel.classList.toggle('active', panel.dataset.panel === name);
    });

    workspaceTitle.textContent = config.title;
    workspaceDesc.textContent = config.desc;
    workspaceEndpoint.textContent = config.endpoint;

    if (!initialized.has(name)) {
        initialized.add(name);
        try {
            config.init();
        } catch (error) {
            console.error(`初始化 ${name} 面板失败`, error);
            showToast(`初始化 ${config.title} 失败：${error.message}`, 'error');
        }
    }
}

function initNav() {
    rail.addEventListener('click', (event) => {
        const item = event.target.closest('.rail-item');
        if (!item) return;
        activateTab(item.dataset.tab);
    });
    activateTab('chat');
}

// ===== 统一引擎状态 =====
function setChip(chip, text, stateClass, icon) {
    chip.className = `status-chip ${stateClass}`.trim();
    chip.innerHTML = `<i class="fas ${icon}"></i> ${text}`;
}

function statusRow(label, value) {
    const row = document.createElement('div');
    row.className = 'status-row';
    const key = document.createElement('span');
    key.textContent = label;
    const val = document.createElement('span');
    val.textContent = String(value);
    row.append(key, val);
    return row;
}

function renderInspector(status, catalog) {
    inspectorStatus.innerHTML = '';
    const slots = Array.isArray(catalog?.slots) ? catalog.slots : [];
    const loaded = slots.filter((slot) => slot.loaded).length;
    inspectorStatus.append(
        statusRow('统一引擎', status?.enabled ? '启用' : '未启用'),
        statusRow('图像引擎', status?.image_enabled ? '可用' : '不可用'),
        statusRow('模型数量', Array.isArray(catalog?.models) ? catalog.models.length : '—'),
        statusRow('槽位在位', `${loaded} / ${slots.length}`),
    );

    inspectorSlots.innerHTML = '';
    if (!slots.length) {
        inspectorSlots.innerHTML = '<span class="muted">调度器未返回槽位</span>';
        return;
    }
    for (const slot of slots) {
        const row = document.createElement('div');
        row.className = 'slot-row';
        const dot = document.createElement('span');
        dot.className = `slot-dot ${slot.loaded ? 'ready' : ''}`.trim();
        const name = document.createElement('span');
        name.className = 'slot-name';
        name.textContent = `${slot.slot} · ${slot.model || '空载'}`;
        row.append(dot, name);
        inspectorSlots.append(row);
    }
}

async function refreshStatus() {
    btnRefresh.disabled = true;
    setChip(chipEngine, '检测中…', '', 'fa-circle-notch fa-spin');

    const [statusResult, catalogResult] = await Promise.allSettled([
        studio.status(),
        studio.models.list(),
    ]);

    const status = statusResult.status === 'fulfilled' ? statusResult.value : null;
    const catalog = catalogResult.status === 'fulfilled' ? catalogResult.value : null;

    if (status) {
        setChip(
            chipEngine,
            status.enabled ? '引擎在线' : '引擎未启用',
            status.enabled ? 'is-ok' : 'is-off',
            status.enabled ? 'fa-circle' : 'fa-circle-xmark',
        );
        setChip(
            chipImage,
            status.image_enabled ? '图像可用' : '图像不可用',
            status.image_enabled ? 'is-ok' : 'is-off',
            'fa-image',
        );
    } else {
        setChip(chipEngine, '引擎不可达', 'is-off', 'fa-triangle-exclamation');
        setChip(chipImage, '图像未知', 'is-off', 'fa-image');
    }

    if (catalog) {
        const count = Array.isArray(catalog.models) ? catalog.models.length : 0;
        const slots = Array.isArray(catalog.slots) ? catalog.slots : [];
        const loaded = slots.filter((slot) => slot.loaded).length;
        setChip(chipModels, `模型 ${count} · 在位 ${loaded}`, 'is-ok', 'fa-layer-group');
    } else {
        setChip(chipModels, '模型清单不可达', 'is-off', 'fa-layer-group');
    }

    renderInspector(status, catalog);

    if (!status && !catalog) {
        showToast('统一引擎状态读取失败，请确认琉璃服务已启动', 'error');
    }

    btnRefresh.disabled = false;
}

// ===== 请求活动 =====
function renderActivity() {
    activityList.innerHTML = '';
    if (!activities.length) {
        activityList.innerHTML = '<span class="muted">尚无请求</span>';
        return;
    }
    for (const entry of activities) {
        const item = document.createElement('div');
        item.className = 'activity-item';

        const top = document.createElement('div');
        top.className = 'activity-top';
        const method = document.createElement('span');
        method.className = 'activity-method';
        method.textContent = `${entry.method} · ${formatClock(entry.at)}`;
        const status = document.createElement('span');
        status.className = `activity-status ${entry.ok ? 'is-ok' : 'is-err'}`;
        status.textContent = entry.ok ? `${entry.status} · ${formatMs(entry.ms)}` : `失败 · ${formatMs(entry.ms)}`;
        top.append(method, status);

        const path = document.createElement('span');
        path.className = 'activity-path';
        path.textContent = entry.path;

        item.append(top, path);

        if (entry.error) {
            const error = document.createElement('span');
            error.className = 'activity-error';
            error.textContent = entry.error;
            item.append(error);
        }

        activityList.append(item);
    }
    activityList.scrollTop = activityList.scrollHeight;
}

function initActivity() {
    onActivity((entry) => {
        activities.push(entry);
        renderActivity();
    });
    btnClearActivity.addEventListener('click', () => {
        activities.length = 0;
        renderActivity();
    });
}

// ===== 启动 =====
function start() {
    initTheme();
    initActivity();
    initNav();

    btnRefresh.addEventListener('click', refreshStatus);
    refreshStatus();

    // 供「函数调用」面板与浏览器控制台直接使用
    window.SelenodeStudio = studio;
}

document.addEventListener('DOMContentLoaded', start);
