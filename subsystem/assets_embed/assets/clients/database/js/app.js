/**
 * 星月智能 · 数据库 — 页面装配与操作编排
 */

import { databaseApi } from './api.js';
import { applyBackground } from '/assets/core/background.js';
import { DatabasesView } from './databases.js';
import { WorkspaceView } from './workspace.js';
import { openRowEditor } from './row-editor.js';
import { openSQLConsole } from './sql-console.js';
import {
    applyTheme,
    confirmDialog,
    toggleTheme,
    toast,
} from './ui.js';

const state = {
    database: null,
    schemaCache: new Map(),
};

const databasesView = new DatabasesView({
    list: document.getElementById('database-list'),
    empty: document.getElementById('database-empty'),
    loading: document.getElementById('database-loading'),
    pager: document.getElementById('database-pager'),
    countEl: document.getElementById('database-count'),
    onOpen: openDatabase,
});

const workspace = new WorkspaceView({
    titleEl: document.getElementById('workspace-title'),
    pathEl: document.getElementById('workspace-path'),
    tableCountEl: document.getElementById('table-count'),
    tableListEl: document.getElementById('table-list'),
    tablePagerEl: document.getElementById('table-pager'),
    schemaTableNameEl: document.getElementById('schema-table-name'),
    schemaWritableEl: document.getElementById('schema-writable'),
    schemaNoteEl: document.getElementById('schema-note'),
    schemaListEl: document.getElementById('schema-list'),
    schemaPagerEl: document.getElementById('schema-pager'),
    dataAreaEl: document.getElementById('data-area'),
    dataTableWrapEl: document.getElementById('data-table-wrap'),
    dataTableEl: document.getElementById('data-table'),
    dataStateEl: document.getElementById('data-state'),
    pagerEl: document.getElementById('data-pager'),
    tableTitleEl: document.getElementById('table-title'),
    tableMetaEl: document.getElementById('table-meta'),
    addRowBtn: document.getElementById('add-row-btn'),
    onEditRow: editRow,
    onDeleteRow: deleteRow,
});

function showView(name) {
    document.getElementById('view-databases').classList.toggle('active', name === 'databases');
    document.getElementById('view-workspace').classList.toggle('active', name === 'workspace');
}

async function openDatabase(path) {
    const file = databasesView.items.find((item) => item.path === path) || { name: path.split('/').pop(), path };
    state.database = file;
    state.schemaCache.clear();
    showView('workspace');
    document.getElementById('add-row-btn').disabled = true;
    await workspace.openDatabase(file);
}

function backToDatabases() {
    state.database = null;
    state.schemaCache.clear();
    showView('databases');
    databasesView.load();
}

async function refreshCurrentView() {
    if (state.database) {
        await workspace.refresh();
        databasesView.load();
        return;
    }
    await databasesView.load();
}

function addRow() {
    if (!state.database || !workspace.schema) return;
    openRowEditor({
        database: state.database,
        schema: workspace.schema,
        mode: 'create',
        onSaved: afterMutation,
    });
}

function editRow(index) {
    if (!state.database || !workspace.schema) return;
    const row = workspace.currentRow(index);
    if (!row || !row.keys) {
        toast('无法取得该行的主键定位信息', 'error');
        return;
    }
    openRowEditor({
        database: state.database,
        schema: workspace.schema,
        mode: 'edit',
        row,
        onSaved: afterMutation,
    });
}

async function deleteRow(index) {
    if (!state.database || !workspace.schema) return;
    const row = workspace.currentRow(index);
    if (!row || !row.keys) {
        toast('无法取得该行的主键定位信息', 'error');
        return;
    }
    const keyText = Object.entries(row.keys)
        .map(([name, value]) => `${name} = ${value === null ? 'NULL' : value}`)
        .join('，');
    const confirmed = await confirmDialog({
        title: '删除行',
        message: `确定删除 ${workspace.schema.table.name} 中 ${keyText} 这一行吗？删除后不可恢复。`,
        confirmText: '删除行',
    });
    if (!confirmed) return;
    try {
        const result = await databaseApi.deleteRow({
            path: state.database.path,
            table: workspace.schema.table.name,
            keys: row.keys,
        });
        toast(result.affected > 0 ? `已删除 ${result.affected} 行` : '没有行被删除', result.affected > 0 ? 'success' : 'error');
        await afterMutation();
    } catch (error) {
        toast(`删除失败：${error.message}`, 'error');
    }
}

async function afterMutation() {
    await workspace.refresh();
}

async function getSchemas() {
    if (!state.database) throw new Error('尚未打开数据库');
    const key = state.database.path;
    if (state.schemaCache.has(key)) return state.schemaCache.get(key);
    const data = await databaseApi.schemas(key);
    const schemas = data?.schemas || [];
    state.schemaCache.set(key, schemas);
    return schemas;
}

function openConsole() {
    if (!state.database) {
        toast('请先打开一个数据库', 'error');
        return;
    }
    openSQLConsole({
        database: state.database,
        getSchemas,
        onExecuted: afterMutation,
    });
}

// ===== 启动 =====
applyTheme();
applyBackground();

document.getElementById('theme-btn').addEventListener('click', toggleTheme);
document.getElementById('refresh-btn').addEventListener('click', refreshCurrentView);
document.getElementById('back-btn').addEventListener('click', backToDatabases);
document.getElementById('add-row-btn').addEventListener('click', addRow);
document.getElementById('sql-console-btn').addEventListener('click', openConsole);

databasesView.load();
