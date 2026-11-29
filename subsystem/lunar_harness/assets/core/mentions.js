/**
 * 星月智能 · 群聊 @ 提及
 *
 * 在输入框中输入 `@` 时弹出成员候选；支持 ↑↓ 选择、Enter/Tab 确认、Esc 关闭。
 * 只负责把“@月华 / @琉璃”插入文本，是否转交对应人格由后端按文本判断。
 */

import { MEMBERS } from './avatar.js';

/**
 * 在光标处插入一条 `@名字 `，供点击/长按头像时直接点名
 *
 * 与候选菜单共用同一份插入格式：光标前不是空白就补一个空格，
 * 插入后把光标放到新增内容末尾，并派发 input 事件让调用方刷新按钮状态。
 *
 * @param {HTMLTextAreaElement} textarea
 * @param {string} name 成员名（月华 / 琉璃）
 * @returns {boolean} 是否插入成功
 */
export function insertMention(textarea, name) {
	if (!textarea || !name) return false;
	const value = textarea.value || '';
	// 输入框没有焦点时追加到末尾，避免把点名塞到已有内容前面
	const focused = document.activeElement === textarea;
	const start = focused && typeof textarea.selectionStart === 'number'
		? textarea.selectionStart
		: value.length;
	const end = focused && typeof textarea.selectionEnd === 'number' ? textarea.selectionEnd : start;
	const before = value.slice(0, start);
	const after = value.slice(end);
	const spacer = before && !/\s$/.test(before) ? ' ' : '';
	const token = `${spacer}@${name} `;
	textarea.value = before + token + after;
	const caret = before.length + token.length;
	textarea.focus();
	textarea.setSelectionRange(caret, caret);
	textarea.dispatchEvent(new Event('input', { bubbles: true }));
	return true;
}

/**
 * 绑定输入框的提及菜单
 * @param {HTMLTextAreaElement} textarea
 * @param {HTMLElement} menu 菜单容器（绝对定位在输入框上方）
 * @param {{members?: Array<{name:string}>}} [options]
 * @returns {{close: Function}}
 */
export function attachMentionMenu(textarea, menu, options = {}) {
	if (!textarea || !menu) return { close() {} };
	const members = options.members || MEMBERS;
	let query = '';
	let active = 0;
	let visible = false;

	const render = () => {
		const list = members.filter(item => !query || item.name.includes(query));
		if (!list.length) {
			close();
			return;
		}
		active = Math.min(active, list.length - 1);
		menu.innerHTML = '';
		list.forEach((item, index) => {
			const row = document.createElement('button');
			row.type = 'button';
			row.className = 'mention-item' + (index === active ? ' active' : '');
			row.innerHTML = `<span class="mention-at">@</span><span class="mention-name">${item.name}</span>
				<span class="mention-title">${item.title || ''}</span>`;
			row.addEventListener('mousedown', event => {
				event.preventDefault();
				choose(item);
			});
			menu.appendChild(row);
		});
		menu.hidden = false;
		visible = true;
		menu.dataset.count = String(list.length);
	};

	const close = () => {
		menu.hidden = true;
		visible = false;
		menu.innerHTML = '';
		query = '';
		active = 0;
	};

	/** 定位光标前最近的 @，返回 {start, text} */
	const currentMention = () => {
		const caret = textarea.selectionStart;
		const before = textarea.value.slice(0, caret);
		const match = before.match(/(?:^|\s)@([^\s@]*)$/);
		if (!match) return null;
		return { start: before.length - match[1].length - 1, text: match[1] };
	};

	const sync = () => {
		const mention = currentMention();
		if (!mention) {
			close();
			return;
		}
		query = mention.text;
		active = 0;
		render();
	};

	const choose = item => {
		const mention = currentMention();
		if (!mention) {
			close();
			return;
		}
		const insert = `@${item.name} `;
		const caret = textarea.selectionStart;
		textarea.value = textarea.value.slice(0, mention.start) + insert + textarea.value.slice(caret);
		const next = mention.start + insert.length;
		textarea.setSelectionRange(next, next);
		textarea.focus();
		close();
		textarea.dispatchEvent(new Event('input', { bubbles: true }));
	};

	textarea.addEventListener('input', sync);
	textarea.addEventListener('click', sync);
	textarea.addEventListener('keydown', event => {
		if (!visible) return;
		const count = Number(menu.dataset.count || 0);
		if (!count) return;
		if (event.key === 'ArrowDown') {
			event.preventDefault();
			active = (active + 1) % count;
			render();
		} else if (event.key === 'ArrowUp') {
			event.preventDefault();
			active = (active - 1 + count) % count;
			render();
		} else if (event.key === 'Enter' || event.key === 'Tab') {
			event.preventDefault();
			event.stopImmediatePropagation();
			const chosen = members.filter(item => !query || item.name.includes(query))[active];
			if (chosen) choose(chosen);
		} else if (event.key === 'Escape') {
			event.preventDefault();
			close();
		}
	}, true);
	textarea.addEventListener('blur', () => setTimeout(close, 120));

	return { close };
}
