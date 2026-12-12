/**
 * 星月智能 · 安卓端 — 浮层定位
 *
 * 抽成纯函数：只吃矩形与视口尺寸，不碰 DOM。
 * 这样「上方放不下翻到下方」「横向收口」「小三角不越界」这些边界
 * 可以脱离浏览器单独验证，定位失效时也容易判断是计算还是测量的问题。
 */

/**
 * 计算锚定浮层的位置。
 * @param {object} input
 * @param {DOMRect|{left:number,right:number,top:number,bottom:number}} input.rect 锚点（气泡）矩形
 * @param {number} input.width 浮层宽度
 * @param {number} input.height 浮层高度
 * @param {number} input.viewportWidth 视口宽度
 * @param {number} input.viewportHeight 视口高度
 * @param {'start'|'end'} [input.align] 浮层与气泡哪一侧对齐（自己发的消息靠右）
 * @param {number} [input.margin] 与视口边缘的最小间距
 * @param {number} [input.gap] 与气泡的间距
 * @returns {{left:number, top:number, below:boolean, arrowX:number}}
 */
export function computePopoverPosition({
	rect,
	width,
	height,
	viewportWidth,
	viewportHeight,
	align = 'start',
	margin = 10,
	gap = 10
}) {
	let left = align === 'end' ? rect.right - width : rect.left;
	const maxLeft = viewportWidth - width - margin;
	left = Math.max(margin, Math.min(left, maxLeft));

	let top = rect.top - height - gap;
	let below = false;
	// 顶部还要给顶栏留一点，不然浮层会贴上状态栏
	if (top < margin + 8) {
		top = rect.bottom + gap;
		below = true;
	}
	// 翻到下方仍放不下时，整体上移，保证整块可见
	const maxTop = viewportHeight - height - margin;
	if (top > maxTop) top = Math.max(margin + 8, maxTop);

	// 小三角指向气泡靠近内侧的一端，并夹在圆角之内
	const anchor = align === 'end' ? rect.right - 26 : rect.left + 26;
	const arrowX = Math.max(18, Math.min(anchor - left, width - 18));

	return {
		left: Math.round(left),
		top: Math.round(top),
		below,
		arrowX: Math.round(arrowX)
	};
}
