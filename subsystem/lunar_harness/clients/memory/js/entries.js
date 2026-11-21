/**
 * 星月智能 · 记忆库 — 集合内条目列表
 */

import { memoryApi } from './api.js';
import { escapeHtml, formatTime, resolveImageUrl, toast } from './ui.js';

export class EntriesView {
    constructor({ grid, empty, loading, titleEl, countEl, onEdit, onDelete }) {
        this.grid = grid;
        this.empty = empty;
        this.loading = loading;
        this.titleEl = titleEl;
        this.countEl = countEl;
        this.onEdit = onEdit;
        this.onDelete = onDelete;
        this.collection = '';
        this.items = [];
        this.bindEvents();
    }

    bindEvents() {
        this.grid.addEventListener('click', (event) => {
            const action = event.target.closest('[data-action]');
            if (!action) return;
            const card = action.closest('.entry-card');
            if (!card) return;
            const entry = this.items.find((item) => item.id === card.dataset.id);
            if (!entry) return;
            if (action.dataset.action === 'edit') this.onEdit(entry);
            if (action.dataset.action === 'delete') this.onDelete(entry);
        });
    }

    async load(collection) {
        this.collection = collection;
        this.titleEl.textContent = collection;
        this.loading.classList.remove('hidden');
        this.grid.classList.add('hidden');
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
        this.countEl.textContent = String(this.items.length);
        if (this.items.length === 0) {
            this.grid.classList.add('hidden');
            this.renderEmpty('fa-inbox', '这个集合还没有条目', '点击「新增条目」，录入一段文本或上传一张图片。');
            return;
        }
        this.empty.classList.add('hidden');
        this.grid.classList.remove('hidden');
        this.grid.innerHTML = this.items.map((item, index) => this.cardHtml(item, index)).join('');
    }

    cardHtml(entry, index) {
        const isImage = entry.type === 'image' && entry.url;
        const content = escapeHtml(entry.content || '');
        const meta = `
            <div class="entry-meta">
                <span><i class="far fa-clock"></i> ${formatTime(entry.timestamp)}</span>
                <span>${isImage ? '图片记忆' : '文本记忆'}</span>
            </div>
        `;
        const actions = `
            <div class="entry-actions">
                <button class="btn sm" type="button" data-action="edit">
                    <i class="fas fa-pen"></i><span>编辑</span>
                </button>
                <button class="btn sm danger" type="button" data-action="delete">
                    <i class="fas fa-trash-can"></i><span>删除</span>
                </button>
            </div>
        `;
        if (isImage) {
            const url = escapeHtml(resolveImageUrl(entry.url));
            return `
                <article class="entry-card entry-image-card" data-id="${escapeHtml(entry.id)}" style="animation-delay:${Math.min(index * 30, 240)}ms">
                    <a class="entry-thumb-wrap" href="${url}" target="_blank" rel="noopener" title="在新窗口查看图片">
                        <img class="entry-thumb" src="${url}" alt="记忆图片" loading="lazy">
                    </a>
                    <div class="entry-type-line image"><i class="fas fa-image"></i><span>图片描述</span></div>
                    <p class="entry-text">${content || '（暂无描述）'}</p>
                    ${meta}
                    ${actions}
                </article>
            `;
        }
        return `
            <article class="entry-card entry-text-card" data-id="${escapeHtml(entry.id)}" style="animation-delay:${Math.min(index * 30, 240)}ms">
                <div class="entry-type-line"><i class="fas fa-align-left"></i><span>文本</span></div>
                <p class="entry-text">${content}</p>
                ${meta}
                ${actions}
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
