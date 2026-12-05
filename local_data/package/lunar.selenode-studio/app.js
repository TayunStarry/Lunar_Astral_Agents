// ===== 月枢统一工作室 · 入口 =====
// 编排导航、主题、统一引擎状态、请求活动与八个功能面板。

import { onActivity, studio } from './js/api.js';
import { initAlign } from './js/align.js';
import { initAsr } from './js/asr.js';
import { initChat } from './js/chat.js';
import { initEmbed } from './js/embed.js';
import { initFunctions } from './js/functions.js';
import { initImage } from './js/image.js';
import { initModels } from './js/models.js';
import { initMusic } from './js/music.js';
import { initOverview, renderOverview } from './js/overview.js';
import { initSeparate } from './js/separate.js';
import { initTts } from './js/tts.js';
import { $, $$, formatClock, formatMs, showToast } from './js/shared.js';

const TABS = {
    overview: {
        title: '引擎总览',
        desc: '后端探测、槽位占用与全部模型的能力矩阵；从这里直达每个功能面板。',
        endpoint: 'GET /agent/status',
        init: initOverview,
    },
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
        desc: '统一播报链路 /broadcaster/*，按能力矩阵切换 Qwen、QwenDesign、OmniVoice 与 GPT-SoVITS。',
        endpoint: 'POST /broadcaster/synthesize',
        init: initTts,
    },
    music: {
        title: '音乐生成',
        desc: 'MiniMax Music 3 整曲生成：描述 + 歌词经 AR / DiT / VAE 三段推理，产物写入 multimedia/generated。',
        endpoint: 'POST /agent/music/generations',
        init: initMusic,
    },
    align: {
        title: '歌词对齐',
        desc: 'Qwen3-ForcedAligner 逐字对齐整曲，返回句级时间轴与逐字时间戳，可直接导出 SRT。',
        endpoint: 'POST /agent/audio/alignments',
        init: initAlign,
    },
    separate: {
        title: '人声分离',
        desc: 'Spleeter 2stems 从整曲中拆出 16 kHz 人声轨；伴奏轨不在当前原生 ABI 返回范围内。',
        endpoint: 'POST /agent/audio/separations',
        init: initSeparate,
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
        title: '模型与槽位',
        desc: '十二个模型按模态分类，逐个显式加载或卸载；槽位在位状态与最近使用一目了然。',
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

const KIND_META = {
    vlm: { label: '多模态', icon: 'fa-comments' },
    llm: { label: '语言', icon: 'fa-bolt' },
    embedding: { label: '嵌入', icon: 'fa-vector-square' },
    asr: { label: '转写', icon: 'fa-microphone-lines' },
    image: { label: '图像', icon: 'fa-image' },
    tts: { label: '合成', icon: 'fa-volume-high' },
    music: { label: '音乐', icon: 'fa-music' },
    align: { label: '对齐', icon: 'fa-align-left' },
    separate: { label: '分离', icon: 'fa-scissors' },
};

const SLOT_LABEL = {
    gpu_generate: 'GPU 生成',
    cpu_embed: 'CPU 嵌入',
    cpu_asr: 'CPU 转写',
    tts: 'TTS',
    cpu_align: 'CPU 对齐',
    cpu_separate: 'CPU 分离',
};

const rail = $('#rail');
const workspaceTitle = $('#workspaceTitle');
const workspaceDesc = $('#workspaceDesc');
const workspaceEndpoint = $('#workspaceEndpoint');
const workspaceCrumb = $('#workspaceCrumb');
const btnTheme = $('#btnTheme');
const btnRefresh = $('#btnRefresh');
const chipEngine = $('#chipEngine');
const chipBackend = $('#chipBackend');
const chipImage = $('#chipImage');
const chipModels = $('#chipModels');
const inspectorStatus = $('#inspectorStatus');
const inspectorSlots = $('#inspectorSlots');
const inspectorKinds = $('#inspectorKinds');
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
    if (workspaceCrumb) workspaceCrumb.textContent = config.title;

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
    // 支持 #tts 这类深链，未命中时回到总览
    const initial = location.hash.replace('#', '');
    activateTab(TABS[initial] ? initial : 'overview');
}

// ===== 统一引擎状态 =====
function setChip(chip, text, stateClass, icon) {
    if (!chip) return;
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

function backendOf(status) {
    const raw = status?.backend;
    if (!raw || typeof raw !== 'object') return null;
    return {
        selected: String(raw.selected || '').toLowerCase(),
        gpu: String(raw.gpu || ''),
        cuda: raw.cuda,
        vulkan: raw.vulkan,
    };
}

function renderInspector(status, catalog) {
    const slots = Array.isArray(catalog?.slots) ? catalog.slots : [];
    const models = Array.isArray(catalog?.models) ? catalog.models : [];
    const loaded = slots.filter((slot) => slot.loaded).length;
    const backend = backendOf(status);

    // 引擎概览：后端 hero + 关键计数
    inspectorStatus.innerHTML = '';
    if (backend?.selected) {
        const hero = document.createElement('div');
        hero.className = 'backend-hero';
        const badge = document.createElement('span');
        badge.className = 'backend-badge';
        badge.textContent = backend.selected.toUpperCase();
        const nameBox = document.createElement('div');
        nameBox.className = 'backend-name';
        nameBox.textContent = backend.gpu || '后端已选定';
        const sub = document.createElement('span');
        sub.className = 'backend-sub';
        const deviceCount = backend.selected === 'cuda'
            ? backend.cuda?.count
            : backend.selected === 'vulkan' ? backend.vulkan?.count : '';
        sub.textContent = `probe · ${backend.selected}${deviceCount ? ` · ${deviceCount} device` : ''}`;
        nameBox.append(sub);
        hero.append(badge, nameBox);
        inspectorStatus.append(hero);
    }
    inspectorStatus.append(
        statusRow('统一引擎', status?.enabled ? '启用' : '未启用'),
        statusRow('图像引擎', status?.image_enabled ? '可用' : '不可用'),
        statusRow('模型数量', models.length || '—'),
        statusRow('槽位在位', `${loaded} / ${slots.length || '—'}`),
    );

    // 槽位
    inspectorSlots.innerHTML = '';
    if (!slots.length) {
        inspectorSlots.innerHTML = '<span class="muted">调度器未返回槽位</span>';
    } else {
        for (const slot of slots) {
            const row = document.createElement('div');
            row.className = 'slot-row';
            const dot = document.createElement('span');
            dot.className = `slot-dot ${slot.loaded ? 'ready' : ''}`.trim();
            const name = document.createElement('span');
            name.className = `slot-name ${slot.loaded ? 'is-loaded' : ''}`.trim();
            const label = SLOT_LABEL[slot.slot] || slot.slot;
            name.textContent = `${label} · ${slot.model || '空载'}`;
            row.append(dot, name);
            inspectorSlots.append(row);
        }
    }

    // 模型构成
    if (inspectorKinds) {
        inspectorKinds.innerHTML = '';
        if (!models.length) {
            inspectorKinds.innerHTML = '<span class="muted">清单不可达</span>';
        } else {
            const counts = new Map();
            for (const model of models) {
                const kind = model.kind || 'other';
                counts.set(kind, (counts.get(kind) || 0) + 1);
            }
            const total = models.length;
            for (const [kind, count] of [...counts.entries()].sort((a, b) => b[1] - a[1])) {
                const meta = KIND_META[kind] || { label: kind, icon: 'fa-cube' };
                const row = document.createElement('div');
                row.className = 'kind-row';
                const label = document.createElement('span');
                label.className = 'kind-label';
                label.innerHTML = `<i class="fas ${meta.icon}"></i>${meta.label}`;
                const bar = document.createElement('span');
                bar.className = 'kind-bar';
                const fill = document.createElement('span');
                fill.style.width = `${Math.round((count / total) * 100)}%`;
                bar.append(fill);
                const num = document.createElement('span');
                num.className = 'kind-count';
                num.textContent = String(count);
                row.append(label, bar, num);
                inspectorKinds.append(row);
            }
        }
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

        const backend = backendOf(status);
        setChip(
            chipBackend,
            backend?.selected ? backend.selected.toUpperCase() : '后端未知',
            backend?.selected ? 'is-ok' : 'is-warn',
            'fa-microchip',
        );
        if (chipBackend) chipBackend.title = backend?.gpu || '统一引擎未返回设备名';
    } else {
        setChip(chipEngine, '引擎不可达', 'is-off', 'fa-triangle-exclamation');
        setChip(chipImage, '图像未知', 'is-off', 'fa-image');
        setChip(chipBackend, '后端未知', 'is-warn', 'fa-microchip');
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
    renderOverview(status, catalog);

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
