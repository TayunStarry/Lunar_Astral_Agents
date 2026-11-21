/**
 * 移动端两态切换：聊天 / 桌宠
 *
 * - 聊天：QQ 群聊列表 + 输入栏
 * - 桌宠：纯人物渲染 + 半透明输入框 + 透明背景
 *
 * 切换入口：聊天模式下为顶部两个图标，桌宠模式下为右上角浮动切换条。
 * 状态写入本地存储。
 */

const MODE_KEY = 'lunar.mobile.mode';
const MODES = ['chat', 'pet'];

/**
 * @param {object} options
 * @param {HTMLElement} options.panel 主面板
 * @param {HTMLTextAreaElement} options.input 输入框
 * @param {HTMLElement[]} [options.buttons] 模式按钮
 * @param {(mode:string)=>void} [options.onMode] 状态变更回调
 */
export function createModeSwitcher({ panel, input, buttons = [], onMode }) {
	let mode = 'chat';

	function applyMode(next, { persist = true } = {}) {
		const target = MODES.includes(next) ? next : 'chat';
		mode = target;
		document.body.dataset.mode = target;
		panel.dataset.view = target;
		buttons.forEach(btn => btn.classList.toggle('active', btn.dataset.mode === target));
		if (input) input.blur();
		if (persist) {
			try {
				localStorage.setItem(MODE_KEY, target);
			} catch {
				// 本地存储不可用时仅在本次会话生效
			}
		}
		onMode?.(target);
	}

	buttons.forEach(btn => {
		btn.addEventListener('click', () => {
			if (btn.dataset.mode === mode) return;
			applyMode(btn.dataset.mode);
		});
	});

	let initial = 'chat';
	try {
		const saved = localStorage.getItem(MODE_KEY);
		if (MODES.includes(saved)) initial = saved;
	} catch {
		// 使用默认值
	}
	applyMode(initial, { persist: false });

	return {
		getMode: () => mode,
		setMode: (next) => applyMode(next),
		isHistoryMode: () => mode === 'chat'
	};
}
