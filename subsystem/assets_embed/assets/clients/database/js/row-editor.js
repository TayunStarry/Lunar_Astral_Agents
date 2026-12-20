/**
 * 星月智能 · 数据库 — 结构驱动的行编辑弹窗
 *
 * 新增 / 编辑表单完全按 PRAGMA 表结构生成：
 * 主键、非空、默认值、生成列都会转成对应控件与提示。
 */

import { databaseApi } from './api.js';
import { escapeHtml, openModal, setButtonBusy, toast } from './ui.js';

function isNumericType(type) {
    const upper = String(type || '').toUpperCase();
    return /INT|REAL|FLOA|DOUB|NUMERIC|DECIMAL/.test(upper);
}

function isIntegerType(type) {
    return String(type || '').toUpperCase().includes('INT');
}

function isLongText(type) {
    const upper = String(type || '').toUpperCase();
    return upper === '' || /TEXT|CHAR|CLOB|BLOB/.test(upper);
}

function isAutoIntegerPK(column, schema) {
    return column.pk && schema.key_columns?.length === 1 && isIntegerType(column.type);
}

/**
 * 打开行编辑弹窗。
 * @param {{database:object, schema:object, mode:'create'|'edit', row?:object|null, onSaved?:Function}} options
 */
export function openRowEditor({ database, schema, mode, row = null, onSaved }) {
    if (!schema?.writable) {
        toast('当前表不支持行级写入', 'error');
        return;
    }
    const isEdit = mode === 'edit';
    const keySet = new Set(schema.key_columns || []);
    const columns = (schema.columns || []).filter((column) => !column.hidden && !column.generated);
    const editable = columns.filter((column) => !isEdit || !keySet.has(column.name));
    const generated = (schema.columns || []).filter((column) => column.generated).map((column) => column.name);

    const fieldsHtml = editable.map((column) => fieldHtml(column, schema, isEdit, row)).join('');
    const keyNote = isEdit
        ? `<div class="field-note">行定位键：${escapeHtml(formatKeys(schema, row?.keys))}</div>`
        : '';
    const generatedNote = generated.length
        ? `<div class="field-note">生成列不参与编辑：${escapeHtml(generated.join('、'))}</div>`
        : '';
    const body = document.createElement('div');
    body.innerHTML = `
        ${keyNote}
        <div class="form-grid">${fieldsHtml || '<div class="field-note">没有可编辑字段</div>'}</div>
        ${generatedNote}
        <div class="editor-error hidden" data-role="error"></div>
    `;

    const handle = openModal({
        title: `${isEdit ? '编辑行' : '新增行'} · ${schema.table.name}`,
        body,
        wide: true,
        footer: `
            <button class="qq-btn" type="button" data-role="cancel">取消</button>
            <button class="qq-btn primary" type="button" data-role="save">
                <i class="fas fa-check"></i><span>${isEdit ? '保存修改' : '新增行'}</span>
            </button>
        `,
    });

    const fieldNodes = Array.from(body.querySelectorAll('.field[data-column]'));
    const entries = editable.map((column) => {
        const field = fieldNodes.find((node) => node.dataset.column === column.name);
        return {
            column,
            field,
            input: field?.querySelector('[data-role="value"]'),
            nullCheckbox: field?.querySelector('[data-role="null"]'),
        };
    });
    const errorEl = body.querySelector('[data-role="error"]');
    const saveButton = handle.footerEl.querySelector('[data-role="save"]');
    handle.footerEl.querySelector('[data-role="cancel"]').addEventListener('click', () => handle.close());

    entries.forEach((entry) => {
        if (entry.nullCheckbox?.checked && entry.input) {
            entry.input.disabled = true;
        }
        entry.nullCheckbox?.addEventListener('change', () => {
            if (!entry.input) return;
            entry.input.disabled = entry.nullCheckbox.checked;
            if (entry.nullCheckbox.checked) entry.input.value = '';
        });
    });

    saveButton.addEventListener('click', async () => {
        hideError(errorEl);
        const collected = collectValues(entries, schema, isEdit);
        if (collected.error) {
            showError(errorEl, collected.error);
            return;
        }
        setButtonBusy(saveButton, true, isEdit ? '保存中…' : '新增中…');
        try {
            if (isEdit) {
                const result = await databaseApi.updateRow({
                    path: database.path,
                    table: schema.table.name,
                    keys: row?.keys || {},
                    values: collected.values,
                });
                toast(result.affected > 0 ? `已更新 ${result.affected} 行` : '没有行被更新（键值可能已变化）', result.affected > 0 ? 'success' : 'error');
            } else {
                const result = await databaseApi.createRow({
                    path: database.path,
                    table: schema.table.name,
                    values: collected.values,
                });
                const suffix = result.last_insert_id ? `（rowid ${result.last_insert_id}）` : '';
                toast(`已新增 1 行${suffix}`, 'success');
            }
            handle.close();
            onSaved?.();
        } catch (error) {
            setButtonBusy(saveButton, false);
            showError(errorEl, error.message);
        }
    });
}

function fieldHtml(column, schema, isEdit, row) {
    const value = row?.values?.[column.name];
    const text = value === null || value === undefined ? '' : String(value);
    const autoPK = !isEdit && isAutoIntegerPK(column, schema);
    const nullable = !column.not_null && !column.pk;
    const hintParts = [];
    if (autoPK) hintParts.push('留空自动生成');
    else if (column.default) hintParts.push(`留空使用默认值（${column.default}）`);
    else if (column.not_null) hintParts.push('必填');
    else hintParts.push('可留空');
    if (isEdit && column.pk) hintParts.push('主键不可修改');
    if (isNumericType(column.type)) hintParts.push('数字');
    const hint = hintParts.join(' · ');
    const tags = [];
    if (column.pk) tags.push('<span class="field-badge pk">主键</span>');
    if (column.not_null) tags.push('<span class="field-badge">非空</span>');
    if (column.generated) tags.push('<span class="field-badge generated">生成列</span>');
    const long = isLongText(column.type);
    const disabled = isEdit && column.pk;
    const control = long
        ? `<textarea class="text-area" data-role="value" ${disabled ? 'disabled' : ''}>${escapeHtml(text)}</textarea>`
        : `<input class="text-input" data-role="value" type="text" ${isNumericType(column.type) ? 'inputmode="decimal"' : ''} value="${escapeHtml(text)}" ${disabled ? 'disabled' : ''}>`;
    const nullToggle = nullable && !column.pk
        ? `<label class="checkbox"><input type="checkbox" data-role="null" ${value === null ? 'checked' : ''}> NULL</label>`
        : '';
    return `
        <div class="field${long ? ' full' : ''}" data-column="${escapeHtml(column.name)}">
            <label class="field-label">
                <code>${escapeHtml(column.name)}</code>
                <span class="field-type">${escapeHtml(column.type || '未声明类型')}</span>
                ${tags.join('')}
            </label>
            ${control}
            <div class="field-help"><span>${escapeHtml(hint)}</span>${nullToggle}</div>
        </div>
    `;
}

function collectValues(entries, schema, isEdit) {
    const values = {};
    for (const entry of entries) {
        const { column, input, nullCheckbox } = entry;
        if (input?.disabled && column.pk) continue;
        if (nullCheckbox?.checked) {
            if (column.not_null) return { error: `字段 ${column.name} 不能为空` };
            values[column.name] = null;
            continue;
        }
        const raw = input ? input.value : '';
        const empty = raw === '';
        if (empty) {
            if (!isEdit && column.default) continue;
            if (!isEdit && isAutoIntegerPK(column, schema)) continue;
            if (!isEdit && column.pk) return { error: `主键字段 ${column.name} 不能为空` };
            if (isNumericType(column.type)) {
                if (column.not_null) return { error: `字段 ${column.name} 不能为空` };
                values[column.name] = null;
                continue;
            }
            values[column.name] = '';
            continue;
        }
        if (isNumericType(column.type)) {
            const number = Number(raw);
            if (!Number.isFinite(number)) return { error: `字段 ${column.name} 需要数字` };
            if (isIntegerType(column.type)) {
                if (!Number.isInteger(number)) {
                    return { error: `字段 ${column.name} 需要整数` };
                }
                values[column.name] = String(Math.trunc(number));
                continue;
            }
        }
        values[column.name] = raw;
    }
    if (isEdit && Object.keys(values).length === 0) {
        return { error: '没有需要更新的字段' };
    }
    return { values };
}

function formatKeys(schema, keys) {
    if (!keys) return '—';
    return (schema.key_columns || []).map((name) => `${name} = ${keys[name] === null ? 'NULL' : keys[name]}`).join('，');
}

function showError(element, message) {
    element.textContent = message;
    element.classList.remove('hidden');
}

function hideError(element) {
    element.textContent = '';
    element.classList.add('hidden');
}
