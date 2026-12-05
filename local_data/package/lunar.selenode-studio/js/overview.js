// ===== 引擎总览：后端探测、槽位占用、按模态展开的模型能力矩阵与端点表 =====

import { $ } from './shared.js';

const ovHero = $('#ovHero');
const ovCaps = $('#ovCaps');
const ovEndpoints = $('#ovEndpoints');

// 模型 ID → 面板身份（名称、说明、可直达的功能页）
const MODEL_META = {
    primary_reasoning: { name: '主推理', desc: 'Gemma-4 12B · 文本 / 图像输入', tab: 'chat' },
    light_reasoning: { name: '轻量推理', desc: 'Qwen3 0.6B · 快速短答', tab: 'chat' },
    text_embedding: { name: '文本嵌入', desc: 'Qwen3-Embedding 0.6B', tab: 'embed' },
    audio_transcriber: { name: '语音转写', desc: 'Qwen3-ASR 0.6B · 长音频', tab: 'asr' },
    image_generation: { name: '图像生成', desc: 'Qwen-Image 2.1 · 文生图 / 图生图', tab: 'image' },
    tts_qwen_clone: { name: 'Qwen 声音克隆', desc: 'Qwen3-TTS 0.6B · 参考音频', tab: 'tts' },
    tts_qwen_design: { name: 'Qwen 音色设计', desc: 'Qwen3-TTS 1.7B · instruct 指令', tab: 'tts' },
    tts_omnivoice: { name: 'OmniVoice', desc: '属性关键词设计 · 多语言', tab: 'tts' },
    tts_gpt_sovits: { name: 'GPT-SoVITS', desc: 'ONNX Runtime · 参考音频 + 参考文本克隆', tab: 'tts' },
    minimax_music3: { name: 'MiniMax Music 3', desc: '整曲生成 · 配器 / 歌词', tab: 'music' },
    lyrics_aligner: { name: '歌词强制对齐', desc: 'Qwen3-ForcedAligner 0.6B', tab: 'align' },
    vocal_separator: { name: '人声分离', desc: 'Spleeter 2stems · 人声 / 伴奏', tab: 'separate' },
};

const KIND_META = {
    vlm: { label: '多模态', icon: 'fa-comments' },
    llm: { label: '语言', icon: 'fa-bolt' },
    embedding: { label: '嵌入', icon: 'fa-vector-square' },
    asr: { label: '语音转写', icon: 'fa-microphone-lines' },
    image: { label: '图像', icon: 'fa-image' },
    tts: { label: '语音合成', icon: 'fa-volume-high' },
    music: { label: '音乐', icon: 'fa-music' },
    align: { label: '对齐', icon: 'fa-align-left' },
    separate: { label: '分离', icon: 'fa-scissors' },
};

const SLOT_LABEL = {
    gpu_generate: 'GPU 生成槽',
    cpu_embed: 'CPU 嵌入槽',
    cpu_asr: 'CPU 转写槽',
    tts: 'TTS 槽',
    cpu_align: 'CPU 对齐槽',
    cpu_separate: 'CPU 分离槽',
};

const TAB_LABEL = {
    chat: '对话',
    image: '图像生成',
    embed: '文本嵌入',
    asr: '语音转写',
    tts: '语音合成',
    music: '音乐生成',
    align: '歌词对齐',
    separate: '人声分离',
    models: '模型与槽位',
};

// 统一引擎对外端点（与 server/variable.go 的 SystemEndpoints 对齐）
const ENDPOINTS = [
    ['POST', '/agent/chat/completions', '多模态对话，非流式，排队到调度空档'],
    ['POST', '/agent/embeddings', '文本嵌入，OpenAI 兼容 data[0].embedding'],
    ['POST', '/agent/images/generations', '文生图 / 图生图，扩展步数、CFG、采样器'],
    ['POST', '/agent/audio/transcriptions', '语音转写，base64 音频直传'],
    ['POST', '/agent/audio/alignments', '歌词强制对齐，逐字时间戳 + 按行聚合'],
    ['POST', '/agent/audio/separations', '人声分离，输出 16 kHz 人声 WAV'],
    ['POST', '/agent/music/generations', '整曲生成，产物写入 multimedia/generated'],
    ['GET', '/agent/models', '模型清单与槽位状态'],
    ['POST', '/agent/models/load', '显式加载模型（body: model）'],
    ['POST', '/agent/models/unload', '显式卸载模型（body: model）'],
    ['GET', '/agent/status', '运行时状态与后端探测结果'],
    ['POST', '/broadcaster/synthesize', '统一合成入口（Qwen / QwenDesign / OmniVoice / GPTSovits）'],
    ['GET', '/broadcaster/status', '播报槽位观测，零副作用'],
    ['POST', '/broadcaster/activate', '预加载 / 切换在位引擎'],
    ['POST', '/broadcaster/release', '卸载在位播报引擎（幂等）'],
    ['GET', '/broadcaster/capabilities', '引擎能力矩阵与专属端点声明'],
    ['GET', '/broadcaster/omnivoice/languages', 'OmniVoice 语言表（自动对齐槽位）'],
];

function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
}

function parseBackend(backend) {
    if (!backend || typeof backend !== 'object') return { selected: '', gpu: '' };
    return {
        selected: String(backend.selected || '').toLowerCase(),
        gpu: String(backend.gpu || ''),
    };
}

function goTab(name) {
    const item = document.querySelector(`.rail-item[data-tab="${name}"]`);
    if (item) item.click();
}

function renderHero(status, catalog) {
    if (!ovHero) return;
    ovHero.innerHTML = '';

    const models = Array.isArray(catalog?.models) ? catalog.models : [];
    const slots = Array.isArray(catalog?.slots) ? catalog.slots : [];
    const loaded = slots.filter((slot) => slot.loaded).length;
    const backend = parseBackend(status?.backend);
    const online = Boolean(status?.enabled ?? catalog?.enabled);

    const main = element('div', 'ov-hero-main');
    const titleRow = element('div', 'ov-title-row');
    titleRow.append(element('span', online ? 'ov-pulse' : 'ov-pulse is-off'));
    titleRow.append(element('div', 'ov-title', online ? '引擎在线' : '引擎未启用'));
    main.append(titleRow);
    main.append(element(
        'p',
        'ov-sub',
        online
            ? `统一推理运行时已就绪：${models.length} 个模型分布在 ${slots.length} 个槽位，按需装载、空闲卸载。`
            : '统一推理运行时未响应，请确认主程序已启动并完成引擎初始化。',
    ));
    main.append(element(
        'p',
        'ov-note',
        '对话与图像共享 GPU 生成槽，音乐生成独占该槽；Qwen / QwenDesign / OmniVoice / GPT-SoVITS 四类引擎共用单一 TTS 槽位。',
    ));

    const quick = element('div', 'ov-quick');
    for (const [tabKey, label, icon] of [
        ['chat', '发起对话', 'fa-comments'],
        ['image', '生成图像', 'fa-image'],
        ['tts', '合成语音', 'fa-volume-high'],
        ['music', '生成音乐', 'fa-music'],
    ]) {
        const button = element('button', 'ov-quick-btn');
        button.innerHTML = `<i class="fas ${icon}"></i>${label}`;
        button.addEventListener('click', () => goTab(tabKey));
        quick.append(button);
    }
    main.append(quick);

    const metrics = element('div', 'ov-metrics');
    metrics.append(
        metric('计算后端', backend.selected ? backend.selected.toUpperCase() : '未探测', backend.selected ? 'is-accent' : 'is-off'),
        metric('加速设备', backend.gpu || '未返回设备名'),
        metric('图像引擎', status?.image_enabled ? '可用' : '不可用', status?.image_enabled ? 'is-accent' : 'is-off'),
        metric('槽位在位', `${loaded} / ${slots.length || 6}`),
    );

    ovHero.append(main, metrics);
}

function metric(label, value, state = '') {
    const box = element('div', 'ov-metric');
    box.append(element('span', 'ov-metric-label', label));
    box.append(element('span', `ov-metric-value ${state}`.trim(), value));
    return box;
}

function renderCaps(catalog) {
    if (!ovCaps) return;
    ovCaps.innerHTML = '';
    const models = Array.isArray(catalog?.models) ? catalog.models : [];
    const slots = Array.isArray(catalog?.slots) ? catalog.slots : [];
    const loadedModels = new Set(slots.filter((slot) => slot.loaded).map((slot) => slot.model));

    const section = element('div', 'ov-section');
    const head = element('div', 'ov-section-head');
    head.append(element('span', 'ov-section-title', '能力矩阵'));
    head.append(element('span', 'ov-section-note', `MODELS · ${models.length}`));
    section.append(head);

    const grid = element('div', 'ov-grid');
    if (!models.length) {
        grid.append(element('p', 'muted', '模型清单为空：引擎可能未启用，或 /agent/models 不可达。'));
    }

    for (const model of models) {
        grid.append(capabilityCard(model, loadedModels.has(model.id)));
    }
    section.append(grid);
    section.append(element(
        'p',
        'ov-section-foot',
        '音乐生成独占 GPU 生成槽，与对话、图像互斥；歌词对齐与人声分离共用 CPU 侧原生库，GPT-SoVITS 与其余合成引擎共用 TTS 槽。全部能力均可直达面板，也可在「模型与槽位」中显式加载或卸载。',
    ));
    ovCaps.append(section);
}

function capabilityCard(model, loaded) {
    const meta = MODEL_META[model.id] || { name: model.id, desc: model.model || '', tab: '' };
    const kind = KIND_META[model.kind] || { label: model.kind || '—', icon: 'fa-cube' };

    const card = element('div', 'ov-cap');

    const top = element('div', 'ov-cap-top');
    const icon = element('span', 'ov-cap-icon');
    icon.innerHTML = `<i class="fas ${kind.icon}"></i>`;
    const name = element('div', 'ov-cap-name');
    name.append(element('strong', '', meta.name));
    name.append(element('span', '', model.id));
    const state = element('span', 'ov-state', loaded ? '在槽' : (meta.tab ? '待载入' : (meta.note ? '未接 HTTP' : '智能体链路')));
    state.classList.add(loaded ? 'is-loaded' : (meta.tab ? 'is-idle' : 'is-agent'));
    top.append(icon, name, state);
    card.append(top);

    card.append(element('p', 'capability-label', meta.desc));

    const badges = element('div', 'ov-cap-meta');
    badges.append(tag(kind.label, 'accent'));
    badges.append(tag(model.slot || '—'));
    badges.append(tag(model.backend || '—'));
    card.append(badges);

    const foot = element('div', 'ov-cap-foot');
    foot.append(element(
        'span',
        'ov-cap-note',
        meta.tab ? `直达：${TAB_LABEL[meta.tab] || meta.tab}` : (meta.note || '经智能体链路调用'),
    ));
    const link = element('button', 'ov-link');
    link.innerHTML = meta.tab
        ? '打开面板 <i class="fas fa-arrow-right"></i>'
        : '模型管理 <i class="fas fa-arrow-right"></i>';
    link.addEventListener('click', () => goTab(meta.tab || 'models'));
    foot.append(link);
    card.append(foot);

    return card;
}

function tag(text, variant = '') {
    return element('span', `tag ${variant}`.trim(), text);
}

function renderEndpoints() {
    if (!ovEndpoints) return;
    ovEndpoints.innerHTML = '';

    const section = element('div', 'ov-section');
    const head = element('div', 'ov-section-head');
    head.append(element('span', 'ov-section-title', '接口映射'));
    head.append(element('span', 'ov-section-note', 'HTTP · 非流式'));
    section.append(head);

    const grid = element('div', 'ov-endpoint-grid');
    for (const [method, path, desc] of ENDPOINTS) {
        const row = element('div', 'ov-endpoint');
        row.append(element('span', `method ${method.toLowerCase()}`, method));
        row.append(element('span', 'path', path));
        row.append(element('span', 'desc', desc));
        grid.append(row);
    }
    section.append(grid);
    ovEndpoints.append(section);
}

export function renderOverview(status, catalog) {
    if (!ovHero) return;
    renderHero(status, catalog);
    renderCaps(catalog);
}

export function initOverview() {
    renderEndpoints();
    // 首次渲染由 app.js 的统一状态刷新驱动；这里先落一份占位骨架
    if (ovHero && !ovHero.childElementCount) {
        renderHero(null, null);
        renderCaps(null);
    }
}
