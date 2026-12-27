/**
 * 星月智能 · 记忆库 — 集合内条目列表（扁平行 + 分页，按容器高度自适应每页条数）
 */

import { memoryApi } from './api.js';
import { escapeHtml, formatTime, renderPager, resolveImageUrl, toast } from './ui.js';

export class EntriesView {
    constructor({ list, empty, loading, pager, titleEl, countEl, onEdit, onDelete }) {
        this.list = list;
        this.empty = empty;
        this.loading = loading;
        this.pager = pager;
        this.titleEl = titleEl;
        this.countEl = countEl;
        this.onEdit = onEdit;
        this.onDelete = onDelete;
        this.collection = '';
        this.items = [];
        this.page = 1;
        this.pageSize = 1;
        this.bindEvents();
        this.observeResize();
    }

    bindEvents() {
        this.list.addEventListener('click', (event) => {
            const action = event.target.closest('[data-action]');
            if (!action) return;
            const row = action.closest('.entry-row');
            if (!row) return;
            const entry = this.items.find((item) => item.id === row.dataset.id);
            if (!entry) return;
            if (action.dataset.action === 'edit') this.onEdit(entry);
            if (action.dataset.action === 'delete') this.onDelete(entry);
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
        const rowHeight = parseFloat(style.getPropertyValue('--row-h')) || 76;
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

    async load(collection) {
        if (collection !== this.collection) {
            this.collection = collection;
            this.page = 1;
        }
        this.titleEl.textContent = collection;
        this.loading.classList.remove('hidden');
        this.list.classList.add('hidden');
        this.pager.classList.add('hidden');
        this.empty.classList.add('hidden');
        try {
            const data = await memoryApi.listEntries(collection);
            this.items = data?.entries || [];
            this.render();
        } catch (error) {
            this.items = [];
            this.countEl.textContent = '0';
            this.renderEmpty('fa-triangle-exclamation', '加载条目失败', error.message);
            toast(`加载条目失败：${error.message}`, 'error');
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
            this.renderEmpty('fa-inbox', '这个集合还没有条目', '点击「新增条目」，录入一段文本或上传一张图片。');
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
        this.list.innerHTML = slice.map((entry) => this.rowHtml(entry)).join('');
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

    rowHtml(entry) {
        const isImage = entry.type === 'image' && entry.url;
        const content = escapeHtml(entry.content || '');
        const summary = content || (isImage ? '以图片本体生成向量' : '');
        const url = isImage ? escapeHtml(resolveImageUrl(entry.url)) : '';
        const thumb = isImage
            ? `<a class="entry-thumb" href="${url}" target="_blank" rel="noopener" title="在新窗口查看图片">
                    <img src="${url}" alt="记忆图片" loading="lazy">
               </a>`
            : `<span class="entry-thumb icon"><i class="fas fa-align-left"></i></span>`;
        return `
            <article class="list-row entry-row" data-id="${escapeHtml(entry.id)}">
                ${thumb}
                <div class="row-main">
                    <div class="row-title-line">
                        <span class="kind-tag${isImage ? ' image' : ''}">${isImage ? '图片记忆' : '文本记忆'}</span>
                        <span class="row-meta">${formatTime(entry.timestamp)}</span>
                    </div>
                    <p class="entry-text">${summary}</p>
                </div>
                <div class="row-actions">
                    <button class="qq-iconbtn" type="button" data-action="edit" title="编辑" aria-label="编辑条目">
                        <i class="fas fa-pen"></i>
                    </button>
                    <button class="qq-iconbtn danger" type="button" data-action="delete" title="删除" aria-label="删除条目">
                        <i class="fas fa-trash-can"></i>
                    </button>
                </div>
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