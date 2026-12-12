/**
 * 星月智能 · 安卓端 — 层栈与系统外观
 *
 * 抽屉、底部面板、消息操作、整页共用一套开合状态：
 *   - 打开：先取消 hidden，再在下一帧加 is-open，保证过渡从初始位移开始；
 *   - 关闭：移除 is-open，等过渡结束再收起，避免闪断；
 *   - 返回键只关闭最上层，没有层时交还原生（退出确认由宿主处理）。
 */

/** 层从打开到可再次点击的过渡时长（与 shell.css 对齐） */
const CLOSE_DELAY = 320;

export class LayerStack {
	constructor({ app, onChange } = {}) {
		this.app = app || null;
		this.onChange = onChange || null;
		this.layers = new Map();
		this.stack = [];
		this.lastFocus = null;
		this.backHandler = null;
		this.onKeyDown = this.onKeyDown.bind(this);
		document.addEventListener('keydown', this.onKeyDown);
	}

	/**
	 * 注册一个层
	 * @param {string} id 元素 id
	 * @param {{kind?:'sheet'|'page'|'action', onOpen?:Function, onClose?:Function}} [options]
	 */
	register(id, options = {}) {
		const el = document.getElementById(id);
		if (!el) return null;
		const kind = options.kind || this.kindOf(el);
		const entry = {
			id,
			el,
			kind,
			onOpen: options.onOpen || null,
			onClose: options.onClose || null,
			closeTimer: null,
			open: false
		};
		this.layers.set(id, entry);
		el.querySelectorAll('[data-close]').forEach(node => {
			node.addEventListener('click', event => {
				event.preventDefault();
				this.close(id);
			});
		});
		if (kind === 'sheet' || kind === 'action') this.enableDrag(entry);
		return entry;
	}

	kindOf(el) {
		if (el.classList.contains('layer--page')) return 'page';
		if (el.classList.contains('layer--action')) return 'action';
		return 'sheet';
	}

	/** 打开指定层；重复调用保持幂等 */
	open(id) {
		const entry = this.layers.get(id);
		if (!entry || entry.open) return;
		if (entry.closeTimer) {
			clearTimeout(entry.closeTimer);
			entry.closeTimer = null;
		}
		const active = document.activeElement;
		if (active instanceof HTMLElement) this.lastFocus = active;
		entry.open = true;
		entry.el.hidden = false;
		entry.el.setAttribute('aria-hidden', 'false');
		this.stack = this.stack.filter(item => item !== id);
		this.stack.push(id);
		this.syncFrame();
		requestAnimationFrame(() => {
			if (entry.open) entry.el.classList.add('is-open');
		});
		// 延迟到过渡结束再聚焦，避免移动端键盘立刻弹出
		setTimeout(() => {
			if (entry.open) entry.el.querySelector('[autofocus], input, textarea, button')?.focus?.({ preventScroll: true });
		}, 340);
		entry.onOpen?.();
		this.onChange?.(this.depth);
	}

	/** 关闭指定层 */
	close(id) {
		const entry = this.layers.get(id);
		if (!entry || !entry.open) return false;
		entry.open = false;
		entry.el.classList.remove('is-open');
		entry.el.setAttribute('aria-hidden', 'true');
		this.stack = this.stack.filter(item => item !== id);
		this.syncFrame();
		entry.closeTimer = setTimeout(() => {
			entry.closeTimer = null;
			if (!entry.open) entry.el.hidden = true;
		}, CLOSE_DELAY);
		entry.onClose?.();
		if (!this.stack.length && this.lastFocus instanceof HTMLElement) {
			this.lastFocus.focus?.({ preventScroll: true });
			this.lastFocus = null;
		}
		this.onChange?.(this.depth);
		return true;
	}

	/** 关闭最上层；返回是否消费了返回键 */
	closeTop() {
		const id = this.stack[this.stack.length - 1];
		if (!id) return false;
		return this.close(id);
	}

	isOpen(id) {
		return !!this.layers.get(id)?.open;
	}

	get depth() {
		return this.stack.length;
	}

	syncFrame() {
		document.body.classList.toggle('has-layer', this.depth > 0);
		this.app?.classList.toggle('is-pushed', this.stack.some(id => this.layers.get(id)?.kind === 'page'));
	}

	onKeyDown(event) {
		if (event.key !== 'Escape' || !this.depth) return;
		event.preventDefault();
		this.closeTop();
	}

	/** 面板下拉关闭：只绑在手柄上，避免和内容滚动抢手势 */
	enableDrag(entry) {
		const panel = entry.el.querySelector('.sheet, .action-sheet');
		const grip = panel?.querySelector('.sheet-grip');
		if (!panel || !grip) return;
		let startY = 0;
		let delta = 0;
		let tracking = false;

		const reset = () => {
			panel.style.transition = '';
			panel.style.transform = '';
			grip.releasePointerCapture?.(pointerId);
		};
		let pointerId = null;

		grip.addEventListener('pointerdown', event => {
			if (!entry.open) return;
			tracking = true;
			startY = event.clientY;
			delta = 0;
			pointerId = event.pointerId;
			panel.style.transition = 'none';
			grip.setPointerCapture?.(event.pointerId);
		});

		grip.addEventListener('pointermove', event => {
			if (!tracking) return;
			delta = Math.max(0, event.clientY - startY);
			panel.style.transform = `translate3d(0, ${delta}px, 0)`;
		});

		const finish = () => {
			if (!tracking) return;
			tracking = false;
			panel.style.transition = '';
			if (delta > 84) {
				this.close(entry.id);
				setTimeout(() => {
					panel.style.transform = '';
				}, 0);
			} else {
				panel.style.transform = '';
			}
			delta = 0;
		};

		grip.addEventListener('pointerup', finish);
		grip.addEventListener('pointercancel', finish);
	}
}

/** 跟随系统深浅色：令牌已提供 [data-theme='dark']，这里只切换属性 */
export function watchTheme(metaThemeColor) {
	const query = window.matchMedia('(prefers-color-scheme: dark)');
	const apply = () => {
		const dark = query.matches;
		if (dark) document.documentElement.dataset.theme = 'dark';
		else delete document.documentElement.dataset.theme;
		if (metaThemeColor) {
			metaThemeColor.setAttribute('content', dark ? '#171a1f' : '#f5f6f8');
		}
	};
	apply();
	if (typeof query.addEventListener === 'function') query.addEventListener('change', apply);
	else query.addListener?.(apply);
	return apply;
}

/** 把长按/滑动判定与点击隔离开：一次长按之后忽略紧随的 click */
export function attachLongPress(element, handler, { duration = 460, moveTolerance = 10 } = {}) {
	let timer = null;
	let startX = 0;
	let startY = 0;
	let fired = false;

	const clear = () => {
		if (timer) {
			clearTimeout(timer);
			timer = null;
		}
	};

	element.addEventListener('pointerdown', event => {
		if (event.button !== undefined && event.button !== 0) return;
		if (event.target.closest('a, .message-quote-item, .bili-card, .video-container, audio')) return;
		fired = false;
		startX = event.clientX;
		startY = event.clientY;
		timer = setTimeout(() => {
			timer = null;
			fired = true;
			element.classList.add('is-pressing');
			handler();
		}, duration);
	}, { passive: true });

	element.addEventListener('pointermove', event => {
		if (!timer) return;
		if (Math.abs(event.clientX - startX) > moveTolerance || Math.abs(event.clientY - startY) > moveTolerance) clear();
	}, { passive: true });

	element.addEventListener('pointerup', () => {
		if (timer) clear();
		element.classList.remove('is-pressing');
	}, { passive: true });

	element.addEventListener('pointercancel', () => {
		clear();
		element.classList.remove('is-pressing');
	}, { passive: true });

	element.addEventListener('contextmenu', event => {
		event.preventDefault();
		if (fired) {
			fired = false;
			return;
		}
		element.classList.add('is-pressing');
		handler();
	});

	element.addEventListener('click', event => {
		if (!fired) return;
		fired = false;
		event.preventDefault();
		event.stopImmediatePropagation();
	}, true);
}
