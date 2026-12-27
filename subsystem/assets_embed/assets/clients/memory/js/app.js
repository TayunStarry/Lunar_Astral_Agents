/**
 * 星月智能 · 记忆库 — 页面装配与操作编排
 */

import { memoryApi } from './api.js';
import { applyBackground } from '/assets/core/background.js';
import { CollectionsView } from './collections.js';
import { EntriesView } from './entries.js';
import { openEntryEditor } from './editor.js';
import {
    applyTheme,
    confirmDialog,
    openModal,
    setButtonBusy,
    toast,
    toggleTheme,
} from './ui.js';

const state = { collection: '' };

const collectionsView = new CollectionsView({
    list: document.getElementById('collection-list'),
    empty: document.getElementById('collection-empty'),
    loading: document.getElementById('collection-loading'),
    pager: document.getElementById('collection-pager'),
    countEl: document.getElementById('collection-count'),
    onOpen: openCollection,
    onDelete: deleteCollection,
});

const entriesView = new EntriesView({
    list: document.getElementById('entry-list'),
    empty: document.getElementById('entry-empty'),
    loading: document.getElementById('entry-loading'),
    pager: document.getElementById('entry-pager'),
    titleEl: document.getElementById('entries-title'),
    countEl: document.getElementById('entry-count'),
    onEdit: editEntry,
    onDelete: deleteEntry,
});

function showView(name) {
    document.getElementById('view-collections').classList.toggle('active', name === 'collections');
    document.getElementById('view-entries').classList.toggle('active', name === 'entries');
}

function openCollection(name) {
    state.collection = name;
    showView('entries');
    entriesView.load(name);
}

function backToCollections() {
    state.collection = '';
    showView('collections');
    collectionsView.load();
}

async function refreshCurrentView() {
    if (state.collection) {
        await entriesView.load(state.collection);
        collectionsView.load();
        return;
    }
    await collectionsView.load();
}

// ===== 集合操作 =====
function openCreateCollection() {
    const body = document.createElement('div');
    body.innerHTML = `
        <div class="field">
            <label class="field-label" for="collection-name">集合名称</label>
            <input id="collection-name" class="text-input" type="text"
                placeholder="例如：旅行照片、读书笔记…" autocomplete="off" spellcheck="false">
            <span class="field-hint">名称会直接作为记忆库中的集合目录名，不能包含 \\ / : * ? " &lt; &gt; | 等字符。</span>
        </div>
        <div class="editor-error hidden" data-role="error"></div>
    `;
    const handle = openModal({
        title: '新建集合',
        narrow: true,
        body,
        footer: `
            <button class="qq-btn" type="button" data-role="cancel">取消</button>
            <button class="qq-btn primary" type="button" data-role="save">
                <i class="fas fa-plus"></i><span>创建</span>
            </button>
        `,
    });
    const input = body.querySelector('#collection-name');
    const errorEl = body.querySelector('[data-role="error"]');
    const saveButton = handle.footerEl.querySelector('[data-role="save"]');

    handle.footerEl.querySelector('[data-role="cancel"]').addEventListener('click', () => handle.close());

    const submit = async () => {
        const name = input.value.trim();
        if (!name) {
            errorEl.textContent = '请输入集合名称';
            errorEl.classList.remove('hidden');
            input.focus();
            return;
        }
        errorEl.classList.add('hidden');
        setButtonBusy(saveButton, true, '创建中…');
        try {
            await memoryApi.createCollection(name);
            handle.close();
            toast(`集合「${name}」已创建`, 'success');
            await collectionsView.load();
        } catch (error) {
            setButtonBusy(saveButton, false);
            errorEl.textContent = error.message;
            errorEl.classList.remove('hidden');
        }
    };

    saveButton.addEventListener('click', submit);
    input.addEventListener('keydown', (event) => {
        if (event.key === 'Enter') {
            event.preventDefault();
            submit();
        }
    });
    input.focus();
}

async function deleteCollection(name) {
    if (!name) return;
    const item = collectionsView.items.find((collection) => collection.name === name);
    const count = item ? item.count : 0;
    const confirmed = await confirmDialog({
        title: '删除集合',
        message: `确定删除集合「${name}」吗？该集合下的 ${count} 条记忆会一并删除，且不可恢复。`,
        confirmText: '删除集合',
    });
    if (!confirmed) return;
    try {
        await memoryApi.deleteCollection(name);
        toast(`集合「${name}」已删除`, 'success');
        await collectionsView.load();
    } catch (error) {
        toast(`删除集合失败：${error.message}`, 'error');
    }
}

// ===== 条目操作 =====
function addEntry() {
    if (!state.collection) return;
    openEntryEditor({
        collection: state.collection,
        onSaved: refreshAfterEntryChange,
    });
}

function editEntry(entry) {
    if (!state.collection || !entry) return;
    openEntryEditor({
        collection: state.collection,
        entry,
        onSaved: refreshAfterEntryChange,
    });
}

async function deleteEntry(entry) {
    if (!state.collection || !entry) return;
    const confirmed = await confirmDialog({
        title: '删除条目',
        message: '确定删除这条记忆吗？删除后不可恢复，对应的嵌入向量也会一并移除。',
        confirmText: '删除条目',
    });
    if (!confirmed) return;
    try {
        await memoryApi.deleteEntry(state.collection, entry.id);
        toast('条目已删除', 'success');
        await refreshAfterEntryChange();
    } catch (error) {
        toast(`删除条目失败：${error.message}`, 'error');
    }
}

async function refreshAfterEntryChange() {
    if (!state.collection) return;
    await entriesView.load(state.collection);
    collectionsView.load();
}

// ===== 启动 =====
applyTheme();
applyBackground();

document.getElementById('theme-btn').addEventListener('click', toggleTheme);
document.getElementById('refresh-btn').addEventListener('click', refreshCurrentView);
document.getElementById('back-btn').addEventListener('click', backToCollections);
document.getElementById('new-collection-btn').addEventListener('click', openCreateCollection);
document.getElementById('new-entry-btn').addEventListener('click', addEntry);

collectionsView.load();
