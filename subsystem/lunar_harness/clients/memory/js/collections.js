/**
 * 星月智能 · 记忆库 — 集合卡片网格
 */

import { memoryApi } from './api.js';
import { escapeHtml, formatTime, toast } from './ui.js';

export class CollectionsView {
    constructor({ grid, empty, loading, countEl, onOpen, onDelete }) {
        this.grid = grid;
        this.empty = empty;
        this.loading = loading;
        this.countEl = countEl;
        this.onOpen = onOpen;
        this.onDelete = onDelete;
        this.items = [];
        this.bindEvents();
    }

    bindEvents() {
        this.grid.addEventListener('click', (event) => {
            const deleteButton = event.target.closest('.collection-delete');
            if (deleteButton) {
                event.stopPropagation();
                const card = deleteButton.closest('.collection-card');
                if (card) this.onDelete(card.dataset.name);
                return;
            }
            const card = event.target.closest('.collection-card');
            if (card) this.onOpen(card.dataset.name);
        });
        this.grid.addEventListener('keydown', (event) => {
            if (event.key !== 'Enter' && event.key !== ' ') return;
            if (event.target.closest('.collection-delete')) return;
            const card = event.target.closest('.collection-card');
            if (!card) return;
            event.preventDefault();
            this.onOpen(card.dataset.name);
        });
    }

    async load() {
        this.loading.classList.remove('hidden');
        this.grid.classList.add('hidden');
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
        this.countEl.textContent = String(this.items.length);
        if (this.items.length === 0) {
            this.grid.classList.add('hidden');
            this.renderEmpty('fa-folder-open', '还没有记忆集合', '点击右上角「新建集合」，为记忆建立一个可管理的容器。');
            return;
        }
        this.empty.classList.add('hidden');
        this.grid.classList.remove('hidden');
        this.grid.innerHTML = this.items.map((item) => this.cardHtml(item)).join('');
    }

    cardHtml(item) {
        return `
            <article class="collection-card" role="button" tabindex="0" data-name="${escapeHtml(item.name)}">
                <div class="collection-card-head">
                    <span class="collection-icon"><i class="fas fa-folder"></i></span>
                    <button class="collection-delete" type="button" title="删除集合" aria-label="删除集合 ${escapeHtml(item.name)}">
                        <i class="fas fa-trash-can"></i>
                    </button>
                </div>
                <h2 class="collection-name">${escapeHtml(item.name)}</h2>
                <div class="collection-metrics">
                    <span class="metric-pill"><i class="fas fa-note-sticky"></i>${item.count} 条</span>
                </div>
                <div class="collection-foot">
                    <span><i class="far fa-clock"></i>创建于 ${formatTime(item.created_at)}</span>
                    <span class="collection-open-hint">打开 <i class="fas fa-arrow-right"></i></span>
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
