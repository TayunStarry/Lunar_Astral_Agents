/**
 * 星月智能 · 数据库 — 工作区：表与视图列表 / 表结构 / 数据表格
 * 三个列表都按容器高度自动计算每页条数，翻页而不是滚动
 */

import { databaseApi } from './api.js';
import { displayValue, escapeHtml, renderPager, toast } from './ui.js';

const INDEX_COL_WIDTH = 44;
const ACTIONS_COL_WIDTH = 76;
const DATA_COL_MIN_WIDTH = 120;
const SCROLL_GUTTER = 10;

function readCssPx(el, name, fallback) {
    const value = parseFloat(getComputedStyle(el).getPropertyValue(name));
    return Number.isFinite(value) && value > 0 ? value : fallback;
}

/** 计算容器一行不溢出的容纳条数（减去内边距后按固定行高取整） */
function listCapacity(el, rowVar, fallbackRow) {
    const style = getComputedStyle(el);
    const padding = (parseFloat(style.paddingTop) || 0) + (parseFloat(style.paddingBottom) || 0);
    const height = Math.max(0, el.clientHeight - padding);
    const rowHeight = parseFloat(style.getPropertyValue(rowVar)) || fallbackRow;
    return Math.max(1, Math.floor(height / rowHeight));
}

function renderMiniPager(container, attr, page, pageCount) {
    container.innerHTML = `
        <button class="qq-iconbtn" type="button" data-${attr}-page="prev"
            title="上一页" aria-label="上一页" ${page <= 1 ? 'disabled' : ''}>
            <i class="fas fa-chevron-left"></i>
        </button>
        <span class="mini-pager-info">${page} / ${pageCount}</span>
        <button class="qq-iconbtn" type="button" data-${attr}-page="next"
            title="下一页" aria-label="下一页" ${page >= pageCount ? 'disabled' : ''}>
            <i class="fas fa-chevron-right"></i>
        </button>
    `;
}

export class WorkspaceView {
    constructor(options) {
        Object.assign(this, options);
        this.database = null;
        this.tables = [];
        this.table = '';
        this.schema = null;
        this.rows = null;
        this.offset = 0;
        this.limit = 20;
        this.sort = '';
        this.order = 'asc';
        this.requestToken = 0;
        this.tablePage = 1;
        this.tablePageSize = 1;
        this.schemaPage = 1;
        this.schemaPageSize = 1;
        this.fitFrame = 0;
        this.bindEvents();
        this.observeResize();
    }

    bindEvents() {
        this.tableListEl.addEventListener('click', (event) => {
            const item = event.target.closest('[data-table-name]');
            if (item) this.selectTable(item.dataset.tableName);
        });
        this.tablePagerEl.addEventListener('click', (event) => {
            const button = event.target.closest('[data-table-page]');
            if (!button || button.disabled) return;
            this.turnTablePage(button.dataset.tablePage === 'next' ? 1 : -1);
        });
        this.schemaPagerEl.addEventListener('click', (event) => {
            const button = event.target.closest('[data-schema-page]');
            if (!button || button.disabled) return;
            this.turnSchemaPage(button.dataset.schemaPage === 'next' ? 1 : -1);
        });
        this.dataTableEl.addEventListener('click', (event) => {
            const sortHeader = event.target.closest('th[data-sort]');
            if (sortHeader) {
                this.toggleSort(sortHeader.dataset.sort);
                return;
            }
            const action = event.target.closest('[data-row-action]');
            if (!action) return;
            const index = Number(action.dataset.index);
            if (action.dataset.rowAction === 'edit') this.onEditRow(index);
            if (action.dataset.rowAction === 'delete') this.onDeleteRow(index);
        });
        this.pagerEl.addEventListener('click', (event) => {
            const button = event.target.closest('[data-page-action]');
            if (!button || button.disabled) return;
            this.goPage(button.dataset.pageAction === 'next' ? 1 : -1);
        });
    }

    observeResize() {
        if (!('ResizeObserver' in window)) return;
        this.resizeObserver = new ResizeObserver(() => this.scheduleFit());
        this.resizeObserver.observe(this.tableListEl);
        this.resizeObserver.observe(this.schemaListEl);
        this.resizeObserver.observe(this.dataTableWrapEl);
    }

    scheduleFit() {
        if (this.fitFrame) cancelAnimationFrame(this.fitFrame);
        this.fitFrame = requestAnimationFrame(() => {
            this.fitFrame = 0;
            this.fitTableList();
            this.fitSchemaList();
            this.fitDataTable();
        });
    }

    // ===== 打开数据库 =====
    async openDatabase(database) {
        this.database = database;
        this.tables = [];
        this.table = '';
        this.schema = null;
        this.rows = null;
        this.offset = 0;
        this.sort = '';
        this.order = 'asc';
        this.tablePage = 1;
        this.schemaPage = 1;
        this.titleEl.textContent = database.name || '数据库';
        this.pathEl.textContent = database.path || '';
        this.pathEl.title = database.path || '';
        this.tableCountEl.textContent = '0';
        this.tableListEl.innerHTML = '<div class="sidebar-placeholder">正在读取表清单…</div>';
        this.tablePagerEl.classList.add('hidden');
        this.schemaTableNameEl.textContent = '';
        this.schemaWritableEl.classList.add('hidden');
        this.schemaNoteEl.textContent = '选择一张表查看结构';
        this.schemaNoteEl.title = '';
        this.schemaListEl.innerHTML = '';
        this.schemaPagerEl.classList.add('hidden');
        this.tableTitleEl.textContent = '—';
        this.tableMetaEl.textContent = '';
        this.addRowBtn.disabled = true;
        this.showDataState('loading', '正在读取表清单…');

        try {
            const data = await databaseApi.tables(database.path);
            this.tables = data?.tables || [];
            this.tableCountEl.textContent = String(this.tables.length);
            if (this.tables.length === 0) {
                this.tableListEl.innerHTML = '<div class="sidebar-placeholder">数据库里没有表或视图</div>';
                this.tablePagerEl.classList.add('hidden');
                this.schemaNoteEl.textContent = '暂无可查看的表';
                this.showDataState('empty', '数据库里没有表或视图');
                return;
            }
            this.renderTableList();
            await this.selectTable(this.tables[0].name);
        } catch (error) {
            this.tableListEl.innerHTML = '<div class="sidebar-placeholder">读取表清单失败</div>';
            this.tablePagerEl.classList.add('hidden');
            this.showDataState('empty', `读取表清单失败：${error.message}`);
            toast(`读取表清单失败：${error.message}`, 'error');
        }
    }

    async selectTable(name) {
        if (!name || (name === this.table && this.schema)) return;
        this.table = name;
        this.offset = 0;
        this.sort = '';
        this.order = 'asc';
        this.schemaPage = 1;
        this.renderTableList();
        await this.loadTable();
    }

    // ===== 表与视图列表（分页） =====
    fitTableList() {
        if (!this.tables.length || !this.tableListEl.clientHeight) return;
        const nextSize = listCapacity(this.tableListEl, '--row-h', 34);
        if (nextSize === this.tablePageSize) return;
        const firstIndex = (this.tablePage - 1) * this.tablePageSize;
        this.tablePageSize = nextSize;
        this.tablePage = Math.floor(firstIndex / nextSize) + 1;
        this.renderTableList();
    }

    renderTableList() {
        if (!this.tables.length) return;
        if (this.tableListEl.clientHeight) {
            const nextSize = listCapacity(this.tableListEl, '--row-h', 34);
            if (nextSize !== this.tablePageSize) {
                const firstIndex = (this.tablePage - 1) * this.tablePageSize;
                this.tablePageSize = nextSize;
                this.tablePage = Math.floor(firstIndex / nextSize) + 1;
            }
        }
        const pageCount = Math.max(1, Math.ceil(this.tables.length / this.tablePageSize));
        this.tablePage = Math.min(Math.max(1, this.tablePage), pageCount);
        const start = (this.tablePage - 1) * this.tablePageSize;
        const slice = this.tables.slice(start, start + this.tablePageSize);
        this.tableListEl.innerHTML = slice.map((item) => `
            <button class="table-item${item.name === this.table ? ' active' : ''}" type="button"
                data-table-name="${escapeHtml(item.name)}" title="${escapeHtml(item.name)}">
                <i class="fas ${item.type === 'view' ? 'fa-eye' : 'fa-table'}"></i>
                <span class="table-name">${escapeHtml(item.name)}</span>
                ${item.type === 'view' ? '<span class="table-kind">视图</span>' : ''}
            </button>
        `).join('');
        renderMiniPager(this.tablePagerEl, 'table', this.tablePage, pageCount);
        this.tablePagerEl.classList.remove('hidden');
    }

    turnTablePage(delta) {
        const pageCount = Math.max(1, Math.ceil(this.tables.length / this.tablePageSize));
        const next = Math.min(pageCount, Math.max(1, this.tablePage + delta));
        if (next === this.tablePage) return;
        this.tablePage = next;
        this.renderTableList();
    }

    // ===== 表结构（分页） =====
    fitSchemaList() {
        if (!this.schema?.columns?.length || !this.schemaListEl.clientHeight) return;
        const nextSize = listCapacity(this.schemaListEl, '--row-h', 30);
        if (nextSize === this.schemaPageSize) return;
        const firstIndex = (this.schemaPage - 1) * this.schemaPageSize;
        this.schemaPageSize = nextSize;
        this.schemaPage = Math.floor(firstIndex / nextSize) + 1;
        this.renderSchemaList();
    }

    renderSchema() {
        const schema = this.schema;
        if (!schema) return;
        const writable = Boolean(schema.writable);
        const tableName = schema.table?.name || '';
        this.schemaTableNameEl.textContent = tableName;
        this.schemaTableNameEl.title = tableName;
        this.schemaWritableEl.textContent = writable ? '可写' : '只读';
        this.schemaWritableEl.classList.remove('hidden');

        const keyText = schema.rowid_key
            ? '主键：隐式 rowid'
            : (schema.key_columns?.length ? `主键：${schema.key_columns.join(', ')}` : '主键：无');
        const note = [
            keyText,
            schema.without_rowid ? 'WITHOUT ROWID' : '',
            writable ? '直接修改数据库文件，请谨慎操作' : '',
        ].filter(Boolean).join(' · ');
        this.schemaNoteEl.textContent = note;
        this.schemaNoteEl.title = note;
        this.addRowBtn.disabled = !writable;

        this.renderSchemaList();
    }

    renderSchemaList() {
        const columns = this.schema?.columns || [];
        if (columns.length === 0) {
            this.schemaListEl.innerHTML = '<div class="sidebar-placeholder">这张表没有字段</div>';
            this.schemaPagerEl.classList.add('hidden');
            return;
        }
        if (this.schemaListEl.clientHeight) {
            const nextSize = listCapacity(this.schemaListEl, '--row-h', 30);
            if (nextSize !== this.schemaPageSize) {
                const firstIndex = (this.schemaPage - 1) * this.schemaPageSize;
                this.schemaPageSize = nextSize;
                this.schemaPage = Math.floor(firstIndex / nextSize) + 1;
            }
        }
        const pageCount = Math.max(1, Math.ceil(columns.length / this.schemaPageSize));
        this.schemaPage = Math.min(Math.max(1, this.schemaPage), pageCount);
        const start = (this.schemaPage - 1) * this.schemaPageSize;
        const slice = columns.slice(start, start + this.schemaPageSize);
        this.schemaListEl.innerHTML = slice.map((column) => {
            const tags = [];
            if (column.pk) tags.push('<span class="schema-tag pk">主键</span>');
            if (column.not_null && !column.pk) tags.push('<span class="schema-tag">非空</span>');
            if (column.generated) tags.push('<span class="schema-tag generated">生成列</span>');
            if (column.default) tags.push(`<span class="schema-tag">默认</span>`);
            const defaultText = column.default ? ` · 默认 ${column.default}` : '';
            const title = `${column.name} ${column.type || '未声明类型'}${defaultText}`;
            return `
                <div class="schema-item" title="${escapeHtml(title)}">
                    <span class="schema-col-name">${escapeHtml(column.name)}</span>
                    <span class="schema-col-type">${escapeHtml(column.type || '未声明类型')}</span>
                    <span class="schema-tags">${tags.join('')}</span>
                </div>
            `;
        }).join('');
        renderMiniPager(this.schemaPagerEl, 'schema', this.schemaPage, pageCount);
        this.schemaPagerEl.classList.remove('hidden');
    }

    turnSchemaPage(delta) {
        const columns = this.schema?.columns || [];
        const pageCount = Math.max(1, Math.ceil(columns.length / this.schemaPageSize));
        const next = Math.min(pageCount, Math.max(1, this.schemaPage + delta));
        if (next === this.schemaPage) return;
        this.schemaPage = next;
        this.renderSchemaList();
    }

    // ===== 数据表格（按容器高度自动计算每页行数，翻页不滚动） =====
    computeRowLimit() {
        const wrap = this.dataTableWrapEl;
        const style = getComputedStyle(wrap);
        const padding = (parseFloat(style.paddingTop) || 0) + (parseFloat(style.paddingBottom) || 0);
        const height = Math.max(0, wrap.clientHeight - padding);
        const rowHeight = readCssPx(this.dataAreaEl, '--row-h', 36);
        const headHeight = readCssPx(this.dataAreaEl, '--head-h', 36);
        return Math.max(1, Math.floor((height - headHeight - SCROLL_GUTTER) / rowHeight));
    }

    fitDataTable() {
        if (!this.database || !this.table) return;
        const next = this.computeRowLimit();
        if (next === this.limit) return;
        const page = Math.floor(this.offset / this.limit);
        this.limit = next;
        this.offset = page * next;
        this.loadTable();
    }

    async loadTable() {
        if (!this.database || !this.table) return;
        const fit = this.computeRowLimit();
        if (fit !== this.limit) {
            const page = Math.floor(this.offset / this.limit);
            this.limit = fit;
            this.offset = page * fit;
        }
        const token = ++this.requestToken;
        this.showDataState('loading', '正在读取表数据…');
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
            if (token !== this.requestToken) return;
            this.schema = schemaData.schema;
            this.rows = rowsData.result;
            this.offset = Number(this.rows.offset || 0);
            this.limit = Number(this.rows.limit || this.limit);
            // 服务端可能按上限截断 limit，保持与页脚分页口径一致
            this.limit = Math.max(1, this.limit);
            this.renderSchema();
            this.renderData();
        } catch (error) {
            if (token !== this.requestToken) return;
            this.rows = null;
            this.showDataState('empty', `读取表数据失败：${error.message}`);
            toast(`读取表数据失败：${error.message}`, 'error');
        }
    }

    renderData() {
        const result = this.rows;
        const schema = this.schema;
        if (!result || !schema) return;
        const writable = Boolean(schema.writable) && (result.keys?.length || 0) > 0;
        const total = Number(result.total || 0);
        this.tableTitleEl.textContent = this.table;
        this.tableMetaEl.textContent = `${schema.table?.type === 'view' ? '视图' : '表'} · 共 ${total} 行${schema.writable ? '' : ' · 只读'}`;

        if (result.rows.length === 0) {
            if (total > 0 && this.offset > 0) {
                this.goPage(-1);
                return;
            }
            this.showDataState('empty', '这张表没有数据');
            this.pagerEl.classList.add('hidden');
            return;
        }

        const dataColumns = result.columns || [];
        const tableMinWidth = dataColumns.length * DATA_COL_MIN_WIDTH + INDEX_COL_WIDTH + (writable ? ACTIONS_COL_WIDTH : 0);
        this.dataTableEl.style.minWidth = `${tableMinWidth}px`;

        const sortMark = (name) => {
            if (this.sort !== name) return '';
            return `<span class="sort-mark">${this.order === 'asc' ? '▲' : '▼'}</span>`;
        };
        const colgroup = [
            `<col style="width:${INDEX_COL_WIDTH}px">`,
            ...dataColumns.map(() => '<col>'),
            writable ? `<col style="width:${ACTIONS_COL_WIDTH}px">` : '',
        ].join('');
        const head = `
            <thead>
                <tr>
                    <th class="row-index">#</th>
                    ${dataColumns.map((column) => `
                        <th data-sort="${escapeHtml(column)}" title="点击排序：${escapeHtml(column)}">
                            ${escapeHtml(column)}${sortMark(column)}
                        </th>
                    `).join('')}
                    ${writable ? '<th class="actions">操作</th>' : ''}
                </tr>
            </thead>
        `;
        const body = `
            <tbody>
                ${result.rows.map((row, index) => {
                    const rowNumber = this.offset + index + 1;
                    const cells = row.map((value) => {
                        const text = displayValue(value);
                        const isNull = value === null || value === undefined;
                        return `<td class="${isNull ? 'is-null' : ''}" title="${escapeHtml(text)}">${escapeHtml(text)}</td>`;
                    }).join('');
                    const actions = writable ? `
                        <td class="actions">
                            <div class="row-actions">
                                <button class="qq-iconbtn" type="button" data-row-action="edit" data-index="${index}" title="编辑" aria-label="编辑第 ${rowNumber} 行">
                                    <i class="fas fa-pen"></i>
                                </button>
                                <button class="qq-iconbtn danger" type="button" data-row-action="delete" data-index="${index}" title="删除" aria-label="删除第 ${rowNumber} 行">
                                    <i class="fas fa-trash-can"></i>
                                </button>
                            </div>
                        </td>
                    ` : '';
                    return `<tr data-index="${index}"><td class="row-index">${rowNumber}</td>${cells}${actions}</tr>`;
                }).join('')}
            </tbody>
        `;
        this.dataTableEl.innerHTML = `<colgroup>${colgroup}</colgroup>${head}${body}`;

        const pageCount = Math.max(1, Math.ceil(total / this.limit));
        const page = Math.floor(this.offset / this.limit) + 1;
        renderPager(this.pagerEl, page, pageCount);
        this.showDataState('data');
    }

    showDataState(state, message = '') {
        const tableHidden = state !== 'data';
        this.dataTableEl.classList.toggle('hidden', tableHidden);
        this.pagerEl.classList.toggle('hidden', tableHidden);
        if (state === 'data') {
            this.dataStateEl.innerHTML = '';
            this.dataStateEl.classList.add('hidden');
            return;
        }
        if (state === 'loading') {
            this.dataStateEl.innerHTML = `<span class="spinner"></span><span>${escapeHtml(message || '正在读取表数据…')}</span>`;
        } else {
            const hint = this.database
                ? (this.schema?.writable ? '点击右上角「新增行」写入第一条数据。' : '当前数据库为只读模式。')
                : '';
            this.dataStateEl.innerHTML = `
                <i class="fas fa-table"></i>
                <p>${escapeHtml(message || '没有可显示的数据')}</p>
                ${hint ? `<span>${escapeHtml(hint)}</span>` : ''}
            `;
        }
        this.dataStateEl.classList.remove('hidden');
    }

    goPage(delta) {
        const total = Number(this.rows?.total || 0);
        const pageCount = Math.max(1, Math.ceil(total / this.limit));
        const current = Math.floor(this.offset / this.limit);
        const next = Math.min(pageCount - 1, Math.max(0, current + delta));
        if (next === current) return;
        this.offset = next * this.limit;
        this.loadTable();
    }

    toggleSort(column) {
        if (!column) return;
        if (this.sort === column) {
            this.order = this.order === 'asc' ? 'desc' : 'asc';
        } else {
            this.sort = column;
            this.order = 'asc';
        }
        this.offset = 0;
        this.loadTable();
    }

    refresh() {
        if (!this.database) return Promise.resolve();
        return this.loadTable();
    }

    /** 当前页内的原始行对象（含 keys，供编辑/删除定位） */
    currentRow(index) {
        if (!this.rows || index < 0 || index >= this.rows.rows.length) return null;
        const values = {};
        (this.rows.columns || []).forEach((name, i) => {
            values[name] = this.rows.rows[index][i];
        });
        return { values, keys: this.rows.keys?.[index] || null };
    }
}