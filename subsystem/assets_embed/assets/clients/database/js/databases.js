/**
 * 星月智能 · 数据库 — 数据库文件卡片列表
 */

import { databaseApi } from './api.js';
import { escapeHtml, formatBytes, formatTime, toast } from './ui.js';

export class DatabasesView {
    constructor({ grid, empty, loading, countEl, onOpen }) {
        this.grid = grid;
        this.empty = empty;
        this.loading = loading;
        this.countEl = countEl;
        this.onOpen = onOpen;
        this.items = [];
        this.bindEvents();
    }

    bindEvents() {
        this.grid.addEventListener('click', (event) => {
            const card = event.target.closest('.database-card');
            if (card) this.onOpen(card.dataset.path);
        });
        this.grid.addEventListener('keydown', (event) => {
            if (event.key !== 'Enter' && event.key !== ' ') return;
            const card = event.target.closest('.database-card');
            if (!card) return;
            event.preventDefault();
            this.onOpen(card.dataset.path);
        });
    }

    async load() {
        this.loading.classList.remove('hidden');
        this.grid.classList.add('hidden');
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
        this.countEl.textContent = String(this.items.length);
        if (this.items.length === 0) {
            this.grid.classList.add('hidden');
            this.renderEmpty('fa-database', '还没有数据库文件', '把 .db / .sqlite / .sqlite3 文件放进 local_data/database 后点击刷新。');
            return;
        }
        this.empty.classList.add('hidden');
        this.grid.classList.remove('hidden');
        this.grid.innerHTML = this.items.map((item) => this.cardHtml(item)).join('');
    }

    cardHtml(item) {
        const error = item.error ? `<div class="database-error">${escapeHtml(item.error)}</div>` : '';
        return `
            <article class="database-card" role="button" tabindex="0" data-path="${escapeHtml(item.path)}">
                <div class="database-card-head">
                    <span class="database-icon"><i class="fas fa-database"></i></span>
                    <span class="metric-pill"><i class="fas fa-table"></i>${item.tables || 0} 表</span>
                </div>
                <h2 class="database-name">${escapeHtml(item.name)}</h2>
                <div class="database-path">${escapeHtml(item.path)}</div>
                <div class="database-metrics">
                    <span class="metric-pill"><i class="far fa-eye"></i>${item.views || 0} 视图</span>
                    <span class="metric-pill">${formatBytes(item.size)}</span>
                </div>
                ${error}
                <div class="database-foot">
                    <span><i class="far fa-clock"></i>更新于 ${formatTime(item.mtime)}</span>
                    <span class="database-open-hint">打开 <i class="fas fa-arrow-right"></i></span>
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
