/**
 * 星月智能 · 记忆库 — 集合列表（扁平行 + 分页，按容器高度自适应每页条数）
 */

import { memoryApi } from './api.js';
import { escapeHtml, formatTime, renderPager, toast } from './ui.js';

export class CollectionsView {
    constructor({ list, empty, loading, pager, countEl, onOpen, onDelete }) {
        this.list = list;
        this.empty = empty;
        this.loading = loading;
        this.pager = pager;
        this.countEl = countEl;
        this.onOpen = onOpen;
        this.onDelete = onDelete;
        this.items = [];
        this.page = 1;
        this.pageSize = 1;
        this.bindEvents();
        this.observeResize();
    }

    bindEvents() {
        this.list.addEventListener('click', (event) => {
            const action = event.target.closest('[data-action="delete"]');
            if (action) {
                event.stopPropagation();
                const row = action.closest('.collection-row');
                if (row) this.onDelete(row.dataset.name);
                return;
            }
            const row = event.target.closest('.collection-row');
            if (row) this.onOpen(row.dataset.name);
        });
        this.list.addEventListener('keydown', (event) => {
            if (event.key !== 'Enter' && event.key !== ' ') return;
            if (event.target.closest('[data-action]')) return;
            const row = event.target.closest('.collection-row');
            if (!row) return;
            event.preventDefault();
            this.onOpen(row.dataset.name);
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
        const height = this.list.clientHeight;
        const rowHeight = parseFloat(style.getPropertyValue('--row-h')) || 62;
        return Math.max(1, Math.floor(height / rowHeight));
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
            const data = await memoryApi.listCollections();
            this.items = data?.collections || [];
            this.render();
        } catch (error) {
            this.items = [];
            this.countEl.textContent = '0';
            this.renderEmpty('fa-triangle-exclamation', '加载集合失败', error.message);
            toast(`加载集合失败：${error.message}`, 'error');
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
            this.renderEmpty('fa-folder-open', '还没有记忆集合', '点击右上角「新建集合」，为记忆建立一个可管理的容器。');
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
        return `
            <article class="list-row collection-row" role="button" tabindex="0" data-name="${escapeHtml(item.name)}">
                <span class="row-icon"><i class="fas fa-folder"></i></span>
                <div class="row-main">
                    <div class="row-title-line">
                        <h2 class="row-title">${escapeHtml(item.name)}</h2>
                        <span class="row-badge">${item.count} 条</span>
                    </div>
                    <div class="row-sub">创建于 ${formatTime(item.created_at)}</div>
                </div>
                <div class="row-actions">
                    <button class="qq-iconbtn danger" type="button" data-action="delete"
                        title="删除集合" aria-label="删除集合 ${escapeHtml(item.name)}">
                        <i class="fas fa-trash-can"></i>
                    </button>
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