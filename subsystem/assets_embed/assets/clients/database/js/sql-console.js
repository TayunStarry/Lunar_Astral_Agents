/**
 * 星月智能 · 数据库 — SQL 控制台（手写 SQL + 自然语言生成）
 */

import { databaseApi } from './api.js';
import { generateSQL } from './general.js';
import {
    confirmSQL,
    displayValue,
    escapeHtml,
    openModal,
    setButtonBusy,
    toast,
} from './ui.js';

const WRITE_WORDS = new Set(['INSERT', 'UPDATE', 'DELETE', 'REPLACE']);

/**
 * @param {{database:object, getSchemas:Function, onExecuted?:Function}} options
 */
export function openSQLConsole({ database, getSchemas, onExecuted }) {
    let mode = 'sql';
    const drafts = { sql: '', nl: '' };

    const body = document.createElement('div');
    body.innerHTML = `
        <div class="qq-seg sql-tabs" role="tablist" aria-label="SQL 模式">
            <button class="active" type="button" role="tab" data-mode="sql"><i class="fas fa-code"></i> SQL</button>
            <button type="button" role="tab" data-mode="nl"><i class="fas fa-wand-magic-sparkles"></i> 自然语言</button>
        </div>
        <p class="sql-hint" data-role="hint"></p>
        <textarea class="sql-input" data-role="input" spellcheck="false"></textarea>
        <div class="sql-actions">
            <div class="sql-actions-left">
                <span class="sql-status" data-role="status"></span>
            </div>
            <div class="sql-actions-right">
                <button class="qq-btn" type="button" data-role="generate"><i class="fas fa-wand-magic-sparkles"></i><span>生成 SQL</span></button>
                <button class="qq-btn primary" type="button" data-role="execute"><i class="fas fa-play"></i><span>执行</span></button>
            </div>
        </div>
        <div class="sql-warning">写操作只允许单条 INSERT / UPDATE / DELETE；DDL、事务控制与多语句会被后端拒绝。</div>
        <div class="sql-result" data-role="result">
            <div class="sql-message">执行结果会显示在这里。</div>
        </div>
    `;
    const handle = openModal({
        title: `SQL 控制台 · ${database.name}`,
        body,
        wide: true,
        footer: '<button class="qq-btn" type="button" data-role="close">关闭</button>',
    });

    const input = body.querySelector('[data-role="input"]');
    const hint = body.querySelector('[data-role="hint"]');
    const status = body.querySelector('[data-role="status"]');
    const resultEl = body.querySelector('[data-role="result"]');
    const generateButton = body.querySelector('[data-role="generate"]');
    const executeButton = body.querySelector('[data-role="execute"]');
    const tabs = Array.from(body.querySelectorAll('[data-mode]'));

    handle.footerEl.querySelector('[data-role="close"]').addEventListener('click', () => handle.close());
    tabs.forEach((tab) => tab.addEventListener('click', () => switchMode(tab.dataset.mode)));
    generateButton.addEventListener('click', generate);
    executeButton.addEventListener('click', execute);
    input.addEventListener('input', () => {
        drafts[mode] = input.value;
        clearStatus();
    });
    input.addEventListener('keydown', (event) => {
        if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
            event.preventDefault();
            if (mode === 'nl') generate();
            else execute();
        }
    });

    function switchMode(next) {
        if (!['sql', 'nl'].includes(next)) return;
        drafts[mode] = input.value;
        mode = next;
        tabs.forEach((tab) => tab.classList.toggle('active', tab.dataset.mode === next));
        input.value = drafts[next];
        updateModeUI();
        input.focus();
    }

    function updateModeUI() {
        const isNL = mode === 'nl';
        hint.textContent = isNL
            ? '用自然语言描述要查询或修改的数据。生成结果只会回填到 SQL 输入框，不会自动执行。'
            : '手写一条 SQL。Ctrl+Enter 执行；写操作会先弹出 SQL 预览确认。';
        input.placeholder = isNL
            ? '例如：把 users 表里 id 为 3 的 name 改成“月华”'
            : 'SELECT * FROM users LIMIT 20';
        generateButton.classList.toggle('hidden', !isNL);
        executeButton.disabled = isNL;
        executeButton.title = isNL ? '请先生成 SQL' : '';
    }

    function clearStatus() {
        status.textContent = '';
        status.className = 'sql-status';
    }

    function setStatus(text, tone = '') {
        status.textContent = text;
        status.className = `sql-status${tone ? ` ${tone}` : ''}`;
    }

    async function generate() {
        const question = (mode === 'nl' ? input.value : drafts.nl).trim();
        if (!question) {
            setStatus('请先描述想执行的操作', 'error');
            return;
        }
        setButtonBusy(generateButton, true, '生成中…');
        setStatus('正在读取表结构并生成 SQL…');
        try {
            const schemas = await getSchemas();
            const generated = await generateSQL({ schemas, question });
            if (generated.startsWith('无法生成')) {
                setStatus(generated, 'error');
                toast(generated, 'error');
                return;
            }
            const sqlText = normalizeSQL(generated);
            drafts.nl = question;
            drafts.sql = sqlText;
            mode = 'sql';
            input.value = sqlText;
            tabs.forEach((tab) => tab.classList.toggle('active', tab.dataset.mode === 'sql'));
            updateModeUI();
            setStatus('已生成 SQL，可编辑后执行', 'success');
            toast('已生成 SQL，请确认后执行', 'success');
            input.focus();
        } catch (error) {
            setStatus(`生成失败：${error.message}`, 'error');
            toast(`生成 SQL 失败：${error.message}`, 'error');
        } finally {
            setButtonBusy(generateButton, false);
            updateModeUI();
        }
    }

    async function execute() {
        if (mode !== 'sql') return;
        const sqlText = input.value.trim();
        if (!sqlText) {
            setStatus('SQL 不能为空', 'error');
            return;
        }
        if (isWriteSQL(sqlText)) {
            const confirmed = await confirmSQL(sqlText, '执行写操作');
            if (!confirmed) {
                setStatus('已取消执行');
                return;
            }
        }
        setButtonBusy(executeButton, true, '执行中…');
        setStatus('正在执行…');
        try {
            const data = await databaseApi.query(database.path, sqlText);
            renderResult(data.result);
            if (data.result.kind === 'write') {
                setStatus(`已执行，影响 ${data.result.affected} 行`, 'success');
                toast(`SQL 已执行，影响 ${data.result.affected} 行`, 'success');
                onExecuted?.();
            } else {
                setStatus(`查询完成，返回 ${data.result.row_count} 行`, 'success');
            }
        } catch (error) {
            setStatus(`执行失败：${error.message}`, 'error');
            resultEl.innerHTML = `<div class="sql-message error">${escapeHtml(error.message)}</div>`;
            toast(`SQL 执行失败：${error.message}`, 'error');
        } finally {
            setButtonBusy(executeButton, false);
            updateModeUI();
        }
    }

    function renderResult(result) {
        if (!result) {
            resultEl.innerHTML = '<div class="sql-message">没有返回结果。</div>';
            return;
        }
        if (result.kind === 'write') {
            const lastID = result.last_insert_id ? ` · 新 rowid ${result.last_insert_id}` : '';
            resultEl.innerHTML = `<div class="sql-message success">已执行，影响 ${result.affected} 行${lastID}，耗时 ${result.elapsed_ms} ms。</div>`;
            return;
        }
        const flags = result.truncated ? ` · 已截断至 ${result.row_count} 行` : '';
        const head = `<div class="sql-result-head"><span>查询结果</span><span>${result.row_count} 行 · ${result.elapsed_ms} ms${flags}</span></div>`;
        if (!result.columns || result.columns.length === 0) {
            resultEl.innerHTML = `${head}<div class="sql-message">这条语句没有返回列。</div>`;
            return;
        }
        const columns = result.columns.map((name) => `<th>${escapeHtml(name)}</th>`).join('');
        const rows = (result.rows || []).map((row, index) => {
            const cells = row.map((value) => {
                const text = displayValue(value);
                const cls = value === null || value === undefined ? ' class="is-null"' : '';
                return `<td${cls} title="${escapeHtml(text)}">${escapeHtml(text)}</td>`;
            }).join('');
            return `<tr><td class="row-index">${index + 1}</td>${cells}</tr>`;
        }).join('');
        resultEl.innerHTML = `${head}<div class="sql-result-wrap"><table class="data-table">
            <thead><tr><th class="row-index">#</th>${columns}</tr></thead>
            <tbody>${rows}</tbody>
        </table></div>`;
    }

    updateModeUI();
    input.focus();
}

/** 判断 SQL 是否写操作（去掉开头注释后看第一个关键字） */
function isWriteSQL(sqlText) {
    const cleaned = String(sqlText || '')
        .replace(/^\s*(--[^\n]*\n|\/\*[\s\S]*?\*\/\s*)*/g, '')
        .trim();
    const first = cleaned.split(/\s+/)[0]?.toUpperCase() || '';
    return WRITE_WORDS.has(first);
}

/** 去掉模型偶尔附加的 Markdown 代码块 */
function normalizeSQL(text) {
    let trimmed = String(text || '').trim();
    if (!trimmed.startsWith('```')) return trimmed;
    trimmed = trimmed.slice(3);
    const newline = trimmed.indexOf('\n');
    if (newline >= 0) trimmed = trimmed.slice(newline + 1);
    trimmed = trimmed.trim();
    if (trimmed.endsWith('```')) trimmed = trimmed.slice(0, -3).trim();
    return trimmed;
}
