/**
 * 星月智能 · 安卓端 — 搜索页
 *
 * 只检索已加载的会话记录（服务端历史窗口 + 实时消息）。为了让「找到几条」
 * 有明确含义，结果区会标出搜索范围；范围之外还有更早记录时，给出
 * 「加载更早的记录」入口，由 History.loadMore() 向服务端补齐后再检索。
 */

import { resolveMessageIdentity } from '/assets/core/avatar.js';
import { escapeHtml } from '/assets/core/utils.js';
import { formatFullTime } from './thread.js';

export class SearchPage {
	constructor({ input, list, meta, empty, clearBtn, loadOlderBtn, history, onSelect }) {
		this.input = input;
		this.list = list;
		this.meta = meta;
		this.empty = empty;
		this.clearBtn = clearBtn;
		this.loadOlderBtn = loadOlderBtn || null;
		this.history = history;
		this.onSelect = onSelect;
		this.timer = null;
		this.loadingOlder = false;

		this.input?.addEventListener('input', () => {
			const value = this.input.value;
			this.clearBtn.hidden = !value;
			clearTimeout(this.timer);
			this.timer = setTimeout(() => this.render(value), 120);
		});

		this.clearBtn?.addEventListener('click', () => {
			this.input.value = '';
			this.clearBtn.hidden = true;
			this.render('');
			this.input.focus();
		});

		this.loadOlderBtn?.addEventListener('click', () => this.loadOlder());
	}

	/** 打开时重置到上次关键词，方便继续查找 */
	open() {
		this.render(this.input?.value || '');
		setTimeout(() => this.input?.focus({ preventScroll: true }), 320);
	}

	close() {
		this.input?.blur();
	}

	/** 补齐一页更早的记录后重新检索，保持在搜索页 */
	async loadOlder() {
		if (this.loadingOlder || !this.loadOlderBtn) return;
		this.loadingOlder = true;
		this.loadOlderBtn.disabled = true;
		this.meta.textContent = '正在加载更早的记录…';
		try {
			await this.history.loadMore();
		} finally {
			this.loadingOlder = false;
			this.loadOlderBtn.disabled = false;
			this.render(this.input?.value || '');
		}
	}

	setLoadOlderVisible(visible) {
		if (!this.loadOlderBtn) return;
		this.loadOlderBtn.hidden = !visible;
		this.loadOlderBtn.disabled = this.loadingOlder;
	}

	render(rawQuery) {
		if (!this.list || !this.meta || !this.empty) return;
		const query = String(rawQuery || '').trim();
		const scope = this.history.searchScope();
		this.list.innerHTML = '';
		if (!query) {
			this.meta.textContent = '';
			this.empty.hidden = false;
			this.empty.querySelector('p').textContent = '输入关键词，定位那段对话';
			this.setLoadOlderVisible(false);
			return;
		}

		const results = this.history.search(query);
		this.meta.textContent = results.length
			? `在最近 ${scope} 条消息中找到 ${results.length} 条`
			: '';
		this.empty.hidden = results.length > 0;
		if (!results.length) {
			const hasOlder = this.history.hasOlder && scope > 0;
			this.empty.querySelector('p').textContent = hasOlder
				? `最近 ${scope} 条里没有「${query}」`
				: `没有找到「${query}」`;
			this.setLoadOlderVisible(hasOlder);
			return;
		}
		this.setLoadOlderVisible(false);

		const fragment = document.createDocumentFragment();
		results.forEach(result => {
			fragment.appendChild(this.buildRow(result, query));
		});
		this.list.appendChild(fragment);
	}

	buildRow({ record, text, index }, query) {
		const identity = resolveMessageIdentity(record, this.history.thread?.selfName || '我');
		const row = document.createElement('button');
		row.type = 'button';
		row.className = 'search-hit-row';

		const avatar = document.createElement('img');
		avatar.className = 'search-hit-avatar';
		avatar.src = identity.avatar;
		avatar.alt = identity.name;
		avatar.loading = 'lazy';

		const body = document.createElement('span');
		body.className = 'search-hit-body';

		const head = document.createElement('span');
		head.className = 'search-hit-head';
		const name = document.createElement('span');
		name.className = 'search-hit-name';
		name.textContent = identity.name;
		const time = document.createElement('span');
		time.className = 'search-hit-time';
		time.textContent = formatFullTime(record.timestamp);
		head.appendChild(name);
		if (record.categories?.includes('music')) {
			const tag = document.createElement('span');
			tag.className = 'search-hit-tag';
			tag.textContent = '音乐';
			head.appendChild(tag);
		}
		head.appendChild(time);

		const snippet = document.createElement('span');
		snippet.className = 'search-hit-text';
		snippet.innerHTML = this.highlight(text, index, query);

		body.appendChild(head);
		body.appendChild(snippet);
		row.appendChild(avatar);
		row.appendChild(body);

		row.addEventListener('click', () => {
			if (record.id) this.onSelect?.(record.id);
		});
		return row;
	}

	/** 截一段上下文，命中词加 mark */
	highlight(text, index, query) {
		const start = Math.max(0, index - 24);
		const end = Math.min(text.length, index + query.length + 44);
		const beforeRaw = text.slice(start, index);
		const hitRaw = text.slice(index, index + query.length);
		const afterRaw = text.slice(index + query.length, end);
		const prefix = start > 0 ? '…' : '';
		const suffix = end < text.length ? '…' : '';
		return `${prefix}${escapeHtml(beforeRaw)}<mark>${escapeHtml(hitRaw)}</mark>${escapeHtml(afterRaw)}${suffix}`;
	}
}
