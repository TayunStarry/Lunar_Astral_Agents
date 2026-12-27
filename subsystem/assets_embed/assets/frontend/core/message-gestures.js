/**
 * 星月智能 · 三端共享消息手势（主控端 / 访客端 / 安卓端）
 *
 * - 右拖引用：横向向右拖动超过阈值松手触发引用（触摸与鼠标通用）
 * - 双击复制：双击消息气泡复制文本内容，触屏端用双击（两次轻触）兜底
 * - copyableMessageText：统一提取消息可复制的正文（去发送者前缀与思考块）
 */

import { stripDisplayPrefix } from './avatar.js';

/** 超过该横向位移才判定为右拖引用，松手时达到 THRESHOLD 才触发 */
const SWIPE_START = 14;
const SWIPE_THRESHOLD = 52;
const SWIPE_MAX_OFFSET = 64;
/** 触屏双击判定的两次轻触间隔与位置容差 */
const DOUBLE_TAP_INTERVAL = 320;
const DOUBLE_TAP_DISTANCE = 24;
const DOUBLE_TAP_MOVE = 10;

/** 交互控件与媒体节点不参与拖拽手势，避免抢占它们自身的点击行为 */
const SWIPE_IGNORE_SELECTOR = [
	'a, button, input, textarea, select',
	'audio, video',
	'.message-quote-item, .resource-card, .video-container',
	'.msg-avatar, .history-avatar'
].join(', ');

/** 双击复制额外避开图片，避免与图片预览的点击冲突 */
const DOUBLE_CLICK_IGNORE_SELECTOR = `${SWIPE_IGNORE_SELECTOR}, img`;

/**
 * 提取一条消息可复制的文本内容
 *
 * 去掉群聊/发送者前缀、人格自称前缀与思考块；纯媒体消息返回空串，
 * 由调用方提示「没有可复制的文本」。
 *
 * @param {{content?:string, role?:string}} record
 * @returns {string}
 */
export function copyableMessageText(record) {
	if (!record) return '';
	const raw = typeof record.content === 'string' ? record.content : '';
	return stripDisplayPrefix(raw, record.role)
		.replace(/<think>[\s\S]*?<\/think>/gi, '')
		.trim();
}

/**
 * 绑定消息右拖引用
 *
 * 纵向意图交给浏览器滚动（消息行需配 touch-action: pan-y），
 * 横向超过 14px 才接管，滑过阈值松手触发 onQuote。
 *
 * @param {HTMLElement} item 消息行（承载手势与类名）
 * @param {HTMLElement} surface 跟随位移的内容块
 * @param {object} options
 * @param {()=>void} options.onQuote 触发引用回调
 * @param {()=>HTMLElement|null} [options.hint] 引用落点提示节点
 * @param {()=>void} [options.haptic] 触发时的触感反馈
 * @param {number} [options.threshold]
 */
export function attachSwipeQuote(item, surface, options = {}) {
	const { onQuote, hint = () => document.getElementById('swipeHint'), haptic = null } = options;
	if (!item || !surface || typeof onQuote !== 'function') return;

	let pointerId = null;
	let startX = 0;
	let startY = 0;
	let offset = 0;
	let swiping = false;
	let hideTimer = 0;

	const clearHint = () => {
		const node = hint();
		if (!node) return;
		node.classList.remove('is-ready');
		node.hidden = true;
	};

	const release = (activePointerId) => {
		swiping = false;
		item.classList.remove('is-swiping');
		try {
			if (activePointerId != null && item.hasPointerCapture?.(activePointerId)) {
				item.releasePointerCapture(activePointerId);
			}
		} catch {
			// 指针已由浏览器释放时忽略
		}
		surface.style.transition = 'transform 0.2s var(--qq-ease)';
		surface.style.transform = '';
		clearTimeout(hideTimer);
		hideTimer = setTimeout(() => {
			if (!swiping) surface.style.transition = '';
		}, 220);
	};

	item.addEventListener('pointerdown', event => {
		if (event.pointerType === 'mouse' && event.button !== 0) return;
		const target = event.target instanceof Element ? event.target : null;
		if (target && target.closest(SWIPE_IGNORE_SELECTOR)) return;
		pointerId = event.pointerId;
		startX = event.clientX;
		startY = event.clientY;
		offset = 0;
		swiping = false;
	}, { passive: true });

	item.addEventListener('pointermove', event => {
		if (pointerId !== event.pointerId) return;
		const deltaX = event.clientX - startX;
		const deltaY = event.clientY - startY;

		if (!swiping) {
			// 先判方向：纵向位移更大就交还给滚动
			if (Math.abs(deltaY) > 10 && Math.abs(deltaY) > deltaX) {
				pointerId = null;
				return;
			}
			if (deltaX < SWIPE_START || deltaX < Math.abs(deltaY) * 1.4) return;
			swiping = true;
			item.classList.add('is-swiping');
			surface.style.transition = 'none';
			try {
				item.setPointerCapture?.(event.pointerId);
			} catch {
				// 捕获失败不影响手势，只是移出元素后不再跟随
			}
			// 鼠标拖拽可能已经开始选择文本，接管时清掉选区并禁用选中
			window.getSelection?.()?.removeAllRanges?.();
			const node = hint();
			if (node) {
				const rect = surface.getBoundingClientRect();
				node.style.left = `${Math.max(8, rect.left - 34)}px`;
				node.style.top = `${rect.top + rect.height / 2}px`;
				node.hidden = false;
			}
		}

		if (event.cancelable) event.preventDefault();
		offset = Math.min(Math.max(deltaX, 0), SWIPE_MAX_OFFSET);
		surface.style.transform = `translate3d(${offset}px, 0, 0)`;
		hint()?.classList.toggle('is-ready', offset >= (options.threshold || SWIPE_THRESHOLD));
	});

	const finish = event => {
		if (pointerId !== event.pointerId) return;
		const activePointerId = pointerId;
		pointerId = null;
		if (!swiping) return;
		// 系统接管手势（滚动/来电等）时不算松手引用
		const triggered = event.type !== 'pointercancel' && offset >= (options.threshold || SWIPE_THRESHOLD);
		clearHint();
		release(activePointerId);
		if (!triggered) return;
		// 滑动结束后吞掉紧随其后的 click，避免触发图片预览等点击行为
		const swallow = clickEvent => {
			clickEvent.preventDefault();
			clickEvent.stopPropagation();
		};
		item.addEventListener('click', swallow, { capture: true, once: true });
		setTimeout(() => item.removeEventListener('click', swallow, true), 80);
		haptic?.();
		onQuote();
	};

	item.addEventListener('pointerup', finish);
	item.addEventListener('pointercancel', finish);
}

/**
 * 绑定双击复制
 *
 * 主控端走原生 dblclick；触屏端部分 WebView 不会对双击派发 dblclick，
 * 这里额外按两次轻触的间隔与位移兜底，500ms 冷却避免两条路径重复触发。
 *
 * @param {HTMLElement} element 双击监听范围（通常为消息气泡）
 * @param {(event:Event)=>void} handler 复制回调
 * @param {object} [options]
 * @param {()=>void} [options.haptic]
 */
export function attachDoubleClickCopy(element, handler, options = {}) {
	if (!element || typeof handler !== 'function') return;
	const haptic = options.haptic || null;
	let lastTrigger = 0;

	const allowed = event => {
		const target = event.target instanceof Element ? event.target : null;
		return !(target && target.closest(DOUBLE_CLICK_IGNORE_SELECTOR));
	};

	const trigger = event => {
		if (!allowed(event)) return;
		const now = Date.now();
		if (now - lastTrigger < 500) return;
		lastTrigger = now;
		haptic?.();
		handler(event);
	};

	element.addEventListener('dblclick', trigger);

	// 触屏兜底：记录按下起点，只把「两次原地轻触」视为双击
	let down = null;
	let lastTap = null;

	element.addEventListener('pointerdown', event => {
		if (event.pointerType === 'mouse') return;
		down = { id: event.pointerId, x: event.clientX, y: event.clientY };
	}, { passive: true });

	element.addEventListener('pointerup', event => {
		if (event.pointerType === 'mouse') return;
		const start = down && down.id === event.pointerId ? down : null;
		down = null;
		if (!allowed(event)) {
			lastTap = null;
			return;
		}
		if (start && Math.hypot(event.clientX - start.x, event.clientY - start.y) > DOUBLE_TAP_MOVE) {
			lastTap = null;
			return;
		}
		const now = performance.now();
		if (lastTap
			&& now - lastTap.time <= DOUBLE_TAP_INTERVAL
			&& Math.abs(event.clientX - lastTap.x) <= DOUBLE_TAP_DISTANCE
			&& Math.abs(event.clientY - lastTap.y) <= DOUBLE_TAP_DISTANCE) {
			lastTap = null;
			trigger(event);
			return;
		}
		lastTap = { time: now, x: event.clientX, y: event.clientY };
	});

	element.addEventListener('pointercancel', () => {
		down = null;
		lastTap = null;
	});
}