/**
 * 星月智能 · 主控端 Live2D 视图
 *
 * 主控端只保留一种页面内人物渲染：Live2D 视图。
 * 视图地址写在 iframe 的 data-src 上，这里只负责补上同源 ws 地址并延迟加载。
 */

/** 加载并显示 Live2D iframe（首次调用时才设置 src，避免隐藏状态提前拉模型） */
export function applyLive2DFrame(frameOrId) {
	const frame = typeof frameOrId === 'string' ? document.getElementById(frameOrId) : frameOrId;
	if (!frame) return;
	if (!frame.getAttribute('src')) {
		const src = frame.dataset.src;
		if (!src) return;
		frame.src = `${src}&ws=${window.location.host}`;
	}
}