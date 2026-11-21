/**
 * 星月智能 · 数据库 — 表列表、表结构与分页数据表格
 */

import { databaseApi } from './api.js';
import { displayValue, escapeHtml, toast } from './ui.js';

export class WorkspaceView {
    constructor(options) {
        Object.assign(this, options);
        this.database = null;
        this.tables = [];
        this.table = '';
        this.schema = null;
        this.rows = null;
        this.offset = 0;
        this.limit = 100;
        this.sort = '';
        this.order = 'asc';
        this.token = 0;
        this.bindEvents();
    }

    bindEvents() {
        this.tableListEl.addEventListener('click', (event) => {
            const item = event.target.closest('.table-item');
            if (item) this.selectTable(item.dataset.name);
        });
        this.tableListEl.addEventListener('keydown', (event) => {
            if (event.key !== 'Enter' && event.key !== ' ') return;
            const item = event.target.closest('.table-item');
            if (!item) return;
            event.preventDefault();
            this.selectTable(item.dataset.name);
        });
        this.dataTableEl.addEventListener('click', (event) => {
            const sortHeader = event.target.closest('th[data-sort]');
            if (sortHeader) {
                this.toggleSort(sortHeader.dataset.sort);
                return;
            }
            const action = event.target.closest('[data-row-action]');
            if (!action) return;
            const index = Number(action.closest('tr')?.dataset.index);
            if (!Number.isInteger(index)) return;
            if (action.dataset.rowAction === 'edit') this.onEditRow(index);
            if (action.dataset.rowAction === 'delete') this.onDeleteRow(index);
        });
        this.pageSizeEl.addEventListener('change', () => {
            this.limit = Number(this.pageSizeEl.value) || 100;
            this.offset = 0;
            this.loadTable();
        });
        this.pagerEl.addEventListener('click', (event) => {
            const action = event.target.closest('[data-page-action]');
            if (!action) return;
            this.goPage(action.dataset.pageAction === 'next' ? 1 : -1);
        });
    }

    async openDatabase(file) {
        this.database = file;
        this.tables = [];
        this.table = '';
        this.schema = null;
        this.rows = null;
        this.offset = 0;
        this.sort = '';
        this.order = 'asc';
        this.titleEl.textContent = file.name;
        this.pathEl.textContent = file.path;
        this.tableListEl.innerHTML = '<div class="sidebar-placeholder">正在读取表清单…</div>';
        this.schemaPanelEl.innerHTML = '<div class="sidebar-placeholder">正在读取表结构…</div>';
        this.showDataState('loading');
        try {
            const data = await databaseApi.tables(file.path);
            this.tables = data?.tables || [];
            this.tableCountEl.textContent = String(this.tables.length);
            this.renderTableList();
            if (this.tables.length === 0) {
                this.showDataState('empty', '数据库里没有表或视图');
                return;
            }
            await this.selectTable(this.tables[0].name);
        } catch (error) {
            this.showDataState('empty', error.message);
            toast(`读取表清单失败：${error.message}`, 'error');
        }
    }

    renderTableList() {
        if (this.tables.length === 0) {
            this.tableListEl.innerHTML = '<div class="sidebar-placeholder">没有表或视图</div>';
            return;
        }
        this.tableListEl.innerHTML = this.tables.map((table) => `
            <button class="table-item${table.name === this.table ? ' active' : ''}" type="button" data-name="${escapeHtml(table.name)}">
                <i class="fas ${table.type === 'view' ? 'fa-eye' : 'fa-table'}"></i>
                <span>${escapeHtml(table.name)}</span>
                <span class="table-kind">${table.type === 'view' ? '视图' : '表'}</span>
            </button>
        `).join('');
    }

    async selectTable(name) {
        this.table = name;
        this.offset = 0;
        this.sort = '';
        this.order = 'asc';
        this.renderTableList();
        await this.loadTable();
    }

    async loadTable() {
        if (!this.database || !this.table) return;
        const token = ++this.token;
        this.showDataState('loading');
        try {
            const [schemaData, rowsData] = await Promise.all([
                databaseApi.schema(this.database.path, this.table),
                databaseApi.rows(this.database.path, this.table, {
                    offset: this.offset,
                    limit: this.limit,
                    sort: this.sort,
                    order: this.order,
                }),
            ]);
            if (token !== this.token) return;
            this.schema = schemaData.schema;
            this.rows = rowsData.result;
            this.offset = Number(this.rows.offset || 0);
            this.limit = Number(this.rows.limit || this.limit);
            this.renderSchema();
            this.renderData();
        } catch (error) {
            if (token !== this.token) return;
            this.showDataState('empty', error.message);
            toast(`读取表数据失败：${error.message}`, 'error');
        }
    }

    renderSchema() {
        const schema = this.schema;
        if (!schema) {
            this.schemaPanelEl.innerHTML = '<div class="sidebar-placeholder">选择一张表查看结构</div>';
            return;
        }
        const writable = schema.writable
            ? '<span class="schema-tag">可写</span>'
            : '<span class="schema-tag">只读</span>';
        const warning = schema.writable ? ' · 直接修改数据库文件，请谨慎操作' : '';
        const keyText = schema.rowid_key
            ? '主键：隐式 rowid'
            : schema.key_columns?.length
                ? `主键：${schema.key_columns.join(', ')}`
                : '主键：无';
        const columns = (schema.columns || []).map((column) => {
            const tags = [];
            if (column.pk) tags.push('<span class="schema-tag pk">主键</span>');
            if (column.not_null) tags.push('<span class="schema-tag">非空</span>');
            if (column.generated) tags.push('<span class="schema-tag generated">生成列</span>');
            if (column.hidden) tags.push('<span class="schema-tag">隐藏</span>');
            if (column.default) tags.push(`<span class="schema-col-type">默认 ${escapeHtml(column.default)}</span>`);
            return `
                <div class="schema-item">
                    <span class="schema-col-name">${escapeHtml(column.name)}</span>
                    <span class="schema-col-type">${escapeHtml(column.type || '未声明类型')}</span>
                    ${tags.join('')}
                </div>
            `;
        }).join('');
        this.schemaPanelEl.innerHTML = `
            <div class="schema-title"><i class="fas fa-sitemap"></i>表结构 · ${escapeHtml(schema.table.name)}</div>
            <div class="schema-note">${escapeHtml(keyText)} ${writable}${schema.without_rowid ? ' · WITHOUT ROWID' : ''}${escapeHtml(warning)}</div>
            <div class="schema-list">${columns}</div>
        `;
        const writableNow = Boolean(schema.writable);
        this.addRowBtn.disabled = !writableNow;
        this.addRowBtn.title = writableNow ? '' : '视图或缺少主键的表不支持行级写入';
    }

    renderData() {
        const result = this.rows;
        if (!result) {
            this.showDataState('empty', '没有可显示的数据');
            return;
        }
        this.tableTitleEl.textContent = this.table;
        const kind = this.schema?.table?.type === 'view' ? '视图' : '表';
        this.tableMetaEl.textContent = `${kind} · 共 ${result.total} 行${this.schema?.writable ? '' : ' · 只读'}`;
        if (result.rows.length === 0) {
            if (result.total > 0 && this.offset > 0) {
                this.goPage(-1);
                return;
            }
            this.showDataState('empty', '这张表没有数据');
            return;
        }
        this.dataLoadingEl.classList.add('hidden');
        this.dataEmptyEl.classList.add('hidden');
        this.dataTableWrapEl.classList.remove('hidden');
        this.pagerEl.classList.remove('hidden');

        const sortMark = (name) => this.sort === name
            ? `<i class="fas ${this.order === 'desc' ? 'fa-arrow-down' : 'fa-arrow-up'} sort-mark"></i>`
            : '';
        const writable = Boolean(this.schema?.writable) && (result.keys?.length || 0) > 0;
        const head = `<tr><th class="row-index">#</th>${result.columns.map((name) =>
            `<th data-sort="${escapeHtml(name)}">${escapeHtml(name)}${sortMark(name)}</th>`).join('')}${writable ? '<th class="actions">操作</th>' : ''}</tr>`;
        const body = result.rows.map((row, rowIndex) => {
            const cells = row.map((value) => {
                const text = displayValue(value);
                const cls = value === null || value === undefined ? ' class="is-null"' : '';
                return `<td${cls} title="${escapeHtml(text)}">${escapeHtml(text)}</td>`;
            }).join('');
            const actions = writable
                ? `<td class="actions"><div class="row-actions">
                    <button class="btn sm" type="button" data-row-action="edit"><i class="fas fa-pen"></i><span>编辑</span></button>
                    <button class="btn sm danger" type="button" data-row-action="delete"><i class="fas fa-trash-can"></i><span>删除</span></button>
                </div></td>`
                : '';
            return `<tr data-index="${rowIndex}"><td class="row-index">${this.offset + rowIndex + 1}</td>${cells}${actions}</tr>`;
        }).join('');
        this.dataTableEl.innerHTML = `<thead>${head}</thead><tbody>${body}</tbody>`;
        this.renderPager();
    }

    renderPager() {
        const total = Number(this.rows?.total || 0);
        const pageCount = Math.max(1, Math.ceil(total / this.limit));
        const page = Math.floor(this.offset / this.limit) + 1;
        this.pagerEl.innerHTML = `
            <span>第 ${page} / ${pageCount} 页 · 共 ${total} 行</span>
            <div class="pager-actions">
                <button class="btn sm" type="button" data-page-action="prev" ${this.offset <= 0 ? 'disabled' : ''}>上一页</button>
                <button class="btn sm" type="button" data-page-action="next" ${page >= pageCount ? 'disabled' : ''}>下一页</button>
            </div>
        `;
    }

    toggleSort(name) {
        if (this.sort === name) {
            this.order = this.order === 'asc' ? 'desc' : 'asc';
        } else {
            this.sort = name;
            this.order = 'asc';
        }
        this.offset = 0;
        this.loadTable();
    }

    goPage(delta) {
        const total = Number(this.rows?.total || 0);
        const pageCount = Math.max(1, Math.ceil(total / this.limit));
        const next = Math.max(0, Math.min(pageCount - 1, Math.floor(this.offset / this.limit) + delta));
        this.offset = next * this.limit;
        this.loadTable();
    }

    refresh() {
        return this.loadTable();
    }

    showDataState(state, message = '') {
        this.dataLoadingEl.classList.toggle('hidden', state !== 'loading');
        this.dataEmptyEl.classList.toggle('hidden', state !== 'empty');
        this.dataTableWrapEl.classList.toggle('hidden', state !== 'data');
        this.pagerEl.classList.toggle('hidden', state !== 'data');
        if (state === 'empty') {
            this.dataEmptyEl.querySelector('p').textContent = message || '没有可显示的数据';
            this.dataEmptyEl.querySelector('span').textContent = this.schema?.writable
                ? '可以点击「新增行」录入记录，或使用 SQL 控制台查询。'
                : '当前对象为只读，可使用 SQL 控制台查询。';
        }
    }

    currentRow(index) {
        if (!this.rows || index < 0 || index >= this.rows.rows.length) return null;
        const values = {};
        this.rows.columns.forEach((name, i) => {
            values[name] = this.rows.rows[index][i];
        });
        return { values, keys: this.rows.keys?.[index] || null };
    }
}
