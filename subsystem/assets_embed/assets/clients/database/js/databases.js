/**
 * 星月智能 · 数据库 — 数据库文件列表（扁平行 + 分页，按容器高度自适应每页条数）
 */

import { databaseApi } from './api.js';
import {
    escapeHtml,
    formatBytes,
    formatTime,
    renderPager,
    toast,
} from './ui.js';

export class DatabasesView {
    constructor({ list, empty, loading, pager, countEl, onOpen }) {
        this.list = list;
        this.empty = empty;
        this.loading = loading;
        this.pager = pager;
        this.countEl = countEl;
        this.onOpen = onOpen;
        this.items = [];
        this.page = 1;
        this.pageSize = 1;
        this.bindEvents();
        this.observeResize();
    }

    bindEvents() {
        this.list.addEventListener('click', (event) => {
            const row = event.target.closest('.database-row');
            if (row) this.onOpen(row.dataset.path);
        });
        this.list.addEventListener('keydown', (event) => {
            if (event.key !== 'Enter' && event.key !== ' ') return;
            const row = event.target.closest('.database-row');
            if (!row) return;
            event.preventDefault();
            this.onOpen(row.dataset.path);
        });
        this.pager.addEventListener('click', (event) => {
            const button = event.target.closest('[data-page-action]');
            if (!button || button.disabled) return;
            this.goPage(button.dataset.pageAction === 'next' ? 1 : -1);
        });
    }

    observeResize() {
        if (!('ResizeObserver' in window)) return;
        this.resizeObserver = new ResizeObserver(() => this.relayout());
        this.resizeObserver.observe(this.list);
    }

    capacity() {
        const style = getComputedStyle(this.list);
        const rowHeight = parseFloat(style.getPropertyValue('--row-h')) || 68;
        return Math.max(1, Math.floor(this.list.clientHeight / rowHeight));
    }

    relayout() {
        if (!this.items.length || !this.list.clientHeight) return;
        const nextSize = this.capacity();
        if (nextSize === this.pageSize) return;
        const firstIndex = (this.page - 1) * this.pageSize;
        this.pageSize = nextSize;
        this.page = Math.floor(firstIndex / nextSize) + 1;
        this.render();
    }

    async load() {
        this.loading.classList.remove('hidden');
        this.list.classList.add('hidden');
        this.pager.classList.add('hidden');
        this.empty.classList.add('hidden');
        try {
            const data = await databaseApi.list();
            this.items = data?.files || [];
            this.render();
        } catch (error) {
            this.items = [];
            this.countEl.textContent = '0';
            this.renderEmpty('fa-triangle-exclamation', '读取数据库目录失败', error.message);
            toast(`读取数据库目录失败：${error.message}`, 'error');
        } finally {
            this.loading.classList.add('hidden');
        }
    }

    render() {
        const total = this.items.length;
        this.countEl.textContent = String(total);
        if (total === 0) {
            this.list.classList.add('hidden');
            this.pager.classList.add('hidden');
            this.renderEmpty('fa-database', '还没有数据库文件', '把 .db / .sqlite / .sqlite3 文件放进 local_data/database/db 后点击刷新。');
            return;
        }
        this.empty.classList.add('hidden');
        this.list.classList.remove('hidden');
        if (this.list.clientHeight) {
            const nextSize = this.capacity();
            if (nextSize !== this.pageSize) {
                const firstIndex = (this.page - 1) * this.pageSize;
                this.pageSize = nextSize;
                this.page = Math.floor(firstIndex / nextSize) + 1;
            }
        }
        const pageCount = Math.max(1, Math.ceil(total / this.pageSize));
        this.page = Math.min(Math.max(1, this.page), pageCount);
        const start = (this.page - 1) * this.pageSize;
        const slice = this.items.slice(start, start + this.pageSize);
        this.list.innerHTML = slice.map((item) => this.rowHtml(item)).join('');
        renderPager(this.pager, this.page, pageCount);
        this.pager.classList.remove('hidden');
    }

    goPage(delta) {
        const pageCount = Math.max(1, Math.ceil(this.items.length / this.pageSize));
        const next = Math.min(pageCount, Math.max(1, this.page + delta));
        if (next === this.page) return;
        this.page = next;
        this.render();
    }

    rowHtml(item) {
        const meta = `${item.tables || 0} 表 · ${item.views || 0} 视图 · ${formatBytes(item.size)} · 更新于 ${formatTime(item.mtime)}`;
        const sub = item.error
            ? `<div class="row-error" title="${escapeHtml(item.error)}"><i class="fas fa-circle-exclamation"></i> ${escapeHtml(item.error)}</div>`
            : `<div class="row-sub">${escapeHtml(meta)}</div>`;
        return `
            <article class="list-row database-row" role="button" tabindex="0" data-path="${escapeHtml(item.path)}">
                <span class="row-icon"><i class="fas fa-database"></i></span>
                <div class="row-main">
                    <div class="row-title-line">
                        <h2 class="row-title">${escapeHtml(item.name)}</h2>
                    </div>
                    <div class="row-sub row-path" title="${escapeHtml(item.path)}">${escapeHtml(item.path)}</div>
                    ${sub}
                </div>
                <i class="fas fa-chevron-right row-chevron"></i>
            </article>
        `;
    }

    renderEmpty(icon, title, hint) {
        this.empty.querySelector('i').className = `fas ${icon}`;
        this.empty.querySelector('p').textContent = title;
        this.empty.querySelector('span').textContent = hint;
        this.empty.classList.remove('hidden');
    }
}