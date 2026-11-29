// ===== 模型与槽位：/agent/models、load、unload、/agent/status =====

import { studio } from './api.js';
import { $, formatShortTime, showToast } from './shared.js';

const modelsRefresh = $('#modelsRefresh');
const modelsSummary = $('#modelsSummary');
const modelsSlots = $('#modelsSlots');
const modelsTable = $('#modelsTable');
const modelsFilter = $('#modelsFilter');
const modelsCount = $('#modelsCount');

const KIND_LABEL = {
    vlm: '多模态',
    llm: '语言',
    embedding: '嵌入',
    asr: '语音转写',
    image: '图像',
    tts: '语音合成',
    music: '音乐',
    align: '歌词对齐',
    separate: '人声分离',
};

const KIND_ICON = {
    vlm: 'fa-comments',
    llm: 'fa-bolt',
    embedding: 'fa-vector-square',
    asr: 'fa-microphone-lines',
    image: 'fa-image',
    tts: 'fa-volume-high',
    music: 'fa-music',
    align: 'fa-align-left',
    separate: 'fa-scissors',
};

const SLOT_LABEL = {
    gpu_generate: 'GPU 生成槽',
    cpu_embed: 'CPU 嵌入槽',
    cpu_asr: 'CPU 转写槽',
    tts: 'TTS 槽',
    cpu_align: 'CPU 对齐槽',
    cpu_separate: 'CPU 分离槽',
};

let allModels = [];
let allSlots = [];
let activeKind = 'all';

function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
}

function summaryCard(label, value, stateClass = '') {
    const card = element('div', 'summary-card');
    card.append(element('div', `summary-value ${stateClass}`.trim(), value));
    card.append(element('div', 'summary-label', label));
    return card;
}

function renderSlots(slots) {
    modelsSlots.innerHTML = '';
    if (!slots.length) {
        modelsSlots.innerHTML = `
            <div class="empty-state small">
                <i class="fas fa-inbox"></i>
                <p>调度器未返回槽位</p>
            </div>`;
        return;
    }

    const table = element('table', 'models-table');
    table.innerHTML = '<thead><tr><th>槽位</th><th>当前模型</th><th>状态</th><th>载入时间</th><th>最近使用</th></tr></thead>';
    const tbody = element('tbody');

    for (const slot of slots) {
        const tr = element('tr');
        const slotCell = element('td');
        slotCell.append(element('div', '', SLOT_LABEL[slot.slot] || slot.slot));
        const id = element('span', 'tag muted', slot.slot);
        slotCell.append(id);
        slotCell.style.display = 'flex';
        slotCell.style.flexDirection = 'column';
        slotCell.style.gap = '3px';

        const modelCell = element('td', '', slot.model || '空载');
        const stateCell = element('td');
        stateCell.append(element(
            'span',
            `state-badge ${slot.loaded ? 'is-on' : ''}`.trim(),
            slot.loaded ? '在位' : '空载',
        ));

        tr.append(
            slotCell,
            modelCell,
            stateCell,
            element('td', '', formatShortTime(slot.loaded_at)),
            element('td', '', formatShortTime(slot.last_used)),
        );
        tbody.append(tr);
    }

    table.append(tbody);
    modelsSlots.append(table);
}

function actionButton(label, icon, className, handler) {
    const button = element('button', `btn-glass ${className}`.trim());
    button.innerHTML = `<i class="fas ${icon}"></i><span>${label}</span>`;
    button.addEventListener('click', async () => {
        button.disabled = true;
        try {
            await handler();
        } catch (error) {
            showToast(error.message, 'error');
        } finally {
            button.disabled = false;
        }
    });
    return button;
}

function renderFilters() {
    if (!modelsFilter) return;
    modelsFilter.innerHTML = '';
    if (!allModels.length) return;

    const kinds = [...new Set(allModels.map((model) => model.kind || 'other'))];
    const entries = [['all', '全部', allModels.length]];
    for (const kind of kinds) {
        entries.push([kind, KIND_LABEL[kind] || kind, allModels.filter((model) => (model.kind || 'other') === kind).length]);
    }

    for (const [key, label, count] of entries) {
        const chip = element('button', `filter-chip ${activeKind === key ? 'active' : ''}`.trim());
        chip.append(element('span', '', label));
        chip.append(element('span', 'count', String(count)));
        chip.addEventListener('click', () => {
            activeKind = key;
            renderFilters();
            renderModels();
        });
        modelsFilter.append(chip);
    }
}

function renderModels() {
    if (!modelsTable) return;
    modelsTable.innerHTML = '';

    const models = activeKind === 'all'
        ? allModels
        : allModels.filter((model) => (model.kind || 'other') === activeKind);

    if (modelsCount) {
        modelsCount.textContent = activeKind === 'all'
            ? `共 ${allModels.length} 个模型`
            : `筛选 ${models.length} / ${allModels.length}`;
    }

    if (!models.length) {
        modelsTable.innerHTML = `
            <div class="empty-state small">
                <i class="fas fa-inbox"></i>
                <p>模型清单为空</p>
                <span>引擎未启用，或 /agent/models 不可达。</span>
            </div>`;
        return;
    }

    const head = element('div', 'model-list-head');
    head.append(
        element('span', '', '模型 / 文件'),
        element('span', '', '类型 · 槽位 · 后端'),
        element('span', '', '状态'),
        element('span', '', '操作'),
    );
    modelsTable.append(head);

    for (const model of models) {
        const loaded = allSlots.some((slot) => slot.loaded && slot.model === model.id);
        const row = element('div', 'model-row');

        const main = element('div', 'model-main');
        main.append(element('strong', '', model.id));
        main.append(element('span', 'model-file', model.model || '—'));

        const badges = element('div', 'model-badges');
        const kind = element('span', 'kind-badge');
        kind.innerHTML = `<i class="fas ${KIND_ICON[model.kind] || 'fa-cube'}"></i>${KIND_LABEL[model.kind] || model.kind || '—'}`;
        badges.append(kind);
        badges.append(element('span', 'tag', model.slot || '—'));
        badges.append(element('span', 'tag muted', model.backend || '—'));

        const state = element('span', `state-badge ${loaded ? 'is-on' : ''}`.trim(), loaded ? '在位' : '待载入');

        const actions = element('div', 'model-actions');
        if (loaded) {
            actions.append(actionButton('卸载', 'fa-eject', 'is-danger', async () => {
                await studio.models.unload(model.id);
                showToast(`已卸载 ${model.id}`, 'success');
                await refresh(true);
            }));
        } else {
            actions.append(actionButton('加载', 'fa-download', '', async () => {
                await studio.models.load(model.id);
                showToast(`已加载 ${model.id}`, 'success');
                await refresh(true);
            }));
        }

        row.append(main, badges, state, actions);
        modelsTable.append(row);
    }
}

async function refresh(silent = false) {
    if (!silent) modelsRefresh.disabled = true;
    try {
        const [catalog, status] = await Promise.all([
            studio.models.list(),
            studio.status(),
        ]);

        allModels = Array.isArray(catalog?.models) ? catalog.models : [];
        allSlots = Array.isArray(catalog?.slots) ? catalog.slots : [];
        const loaded = allSlots.filter((slot) => slot.loaded).length;

        modelsSummary.innerHTML = '';
        modelsSummary.append(
            summaryCard('统一引擎', catalog?.enabled ? '已启用' : '未启用', catalog?.enabled ? 'is-ok' : 'is-off'),
            summaryCard('图像引擎', status?.image_enabled ? '可用' : '不可用', status?.image_enabled ? 'is-ok' : 'is-off'),
            summaryCard('模型数量', allModels.length),
            summaryCard('槽位在位', `${loaded} / ${allSlots.length}`),
        );

        renderSlots(allSlots);
        renderFilters();
        renderModels();
        if (!silent) showToast('模型清单已刷新', 'success');
    } catch (error) {
        modelsSummary.innerHTML = '';
        modelsSummary.append(summaryCard('读取失败', error.message, 'is-off'));
        showToast(`模型清单读取失败：${error.message}`, 'error');
    } finally {
        modelsRefresh.disabled = false;
    }
}

export function initModels() {
    modelsRefresh.addEventListener('click', () => refresh(false));
    refresh(true);
}
