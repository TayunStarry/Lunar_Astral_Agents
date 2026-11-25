// ===== 模型管理：/agent/models、/agent/models/load、/agent/models/unload、/agent/status =====

import { studio } from './api.js';
import { $, showToast } from './shared.js';

const modelsRefresh = $('#modelsRefresh');
const modelsSummary = $('#modelsSummary');
const modelsSlots = $('#modelsSlots');
const modelsTable = $('#modelsTable');

function summaryCard(label, value, stateClass = '') {
    const card = document.createElement('div');
    card.className = 'summary-card';
    const valueEl = document.createElement('div');
    valueEl.className = `summary-value ${stateClass}`.trim();
    valueEl.textContent = String(value);
    const labelEl = document.createElement('div');
    labelEl.className = 'summary-label';
    labelEl.textContent = label;
    card.append(valueEl, labelEl);
    return card;
}

function cell(text) {
    const td = document.createElement('td');
    td.textContent = text ?? '—';
    return td;
}

function renderSlots(slots) {
    modelsSlots.innerHTML = '';
    if (!Array.isArray(slots) || !slots.length) {
        modelsSlots.innerHTML = `
            <div class="empty-state small">
                <i class="fas fa-inbox"></i>
                <p>调度器未返回槽位</p>
            </div>`;
        return;
    }
    const table = document.createElement('table');
    table.className = 'models-table';
    table.innerHTML = '<thead><tr><th>槽位</th><th>当前模型</th><th>状态</th><th>载入时间</th><th>最近使用</th></tr></thead>';
    const tbody = document.createElement('tbody');
    for (const slot of slots) {
        const tr = document.createElement('tr');
        tr.append(
            cell(slot.slot),
            cell(slot.model || '空载'),
            cell(slot.loaded ? '已载入' : '未载入'),
            cell(slot.loaded_at || '—'),
            cell(slot.last_used || '—'),
        );
        tbody.append(tr);
    }
    table.append(tbody);
    modelsSlots.append(table);
}

function actionButton(label, icon, handler) {
    const button = document.createElement('button');
    button.className = 'btn-glass';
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

function renderModels(models) {
    modelsTable.innerHTML = '';
    if (!Array.isArray(models) || !models.length) {
        modelsTable.innerHTML = `
            <div class="empty-state small">
                <i class="fas fa-inbox"></i>
                <p>模型清单为空</p>
            </div>`;
        return;
    }
    const table = document.createElement('table');
    table.className = 'models-table';
    table.innerHTML = '<thead><tr><th>ID</th><th>类型</th><th>槽位</th><th>后端</th><th>模型文件</th><th>操作</th></tr></thead>';
    const tbody = document.createElement('tbody');

    for (const model of models) {
        const tr = document.createElement('tr');

        tr.append(cell(model.id));

        const kindTd = document.createElement('td');
        const badge = document.createElement('span');
        badge.className = 'kind-badge';
        badge.textContent = model.kind || '—';
        kindTd.append(badge);
        tr.append(kindTd);

        tr.append(cell(model.slot), cell(model.backend), cell(model.model));

        const actions = document.createElement('td');
        const wrap = document.createElement('div');
        wrap.className = 'row-actions';
        wrap.append(
            actionButton('加载', 'fa-download', async () => {
                await studio.models.load(model.id);
                showToast(`已加载 ${model.id}`, 'success');
                await refresh(true);
            }),
            actionButton('卸载', 'fa-eject', async () => {
                await studio.models.unload(model.id);
                showToast(`已卸载 ${model.id}`, 'success');
                await refresh(true);
            }),
        );
        actions.append(wrap);
        tr.append(actions);
        tbody.append(tr);
    }

    table.append(tbody);
    modelsTable.append(table);
}

async function refresh(silent = false) {
    if (!silent) modelsRefresh.disabled = true;
    try {
        const [catalog, status] = await Promise.all([
            studio.models.list(),
            studio.status(),
        ]);

        const models = Array.isArray(catalog?.models) ? catalog.models : [];
        const slots = Array.isArray(catalog?.slots) ? catalog.slots : [];
        const loaded = slots.filter((slot) => slot.loaded).length;

        modelsSummary.innerHTML = '';
        modelsSummary.append(
            summaryCard('统一引擎', catalog?.enabled ? '已启用' : '未启用', catalog?.enabled ? 'is-ok' : 'is-off'),
            summaryCard('图像引擎', status?.image_enabled ? '可用' : '不可用', status?.image_enabled ? 'is-ok' : 'is-off'),
            summaryCard('模型数量', models.length),
            summaryCard('槽位在位', `${loaded} / ${slots.length}`),
        );

        renderSlots(slots);
        renderModels(models);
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
