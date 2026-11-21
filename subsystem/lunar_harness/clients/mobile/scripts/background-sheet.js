import { applyBackground, mountBackgroundControls } from '/assets/core/background.js';

/**
 * 移动端外观设置
 *
 * 弹层内的背景控件与桌面端设置面板完全复用同一份实现。
 */
export function initAppearance() {
	applyBackground();
	document.getElementById('backgroundBtn')?.addEventListener('click', openAppearanceSheet);
}

function openAppearanceSheet() {
	const mask = document.createElement('div');
	mask.className = 'qq-modal-mask';
	mask.id = 'appearanceSheet';
	mask.innerHTML = `
		<div class="qq-modal" role="dialog" aria-label="外观设置">
			<header class="qq-modal-head">
				<h2>外观设置</h2>
				<button class="qq-iconbtn" type="button" data-close title="关闭">
					<i class="fas fa-xmark"></i>
				</button>
			</header>
			<div class="qq-modal-body">
				<section class="appearance-section">
					<h3 class="appearance-title">背景</h3>
					<div data-panel></div>
				</section>
			</div>
		</div>`;
	const close = () => {
		mask.classList.remove('visible');
		setTimeout(() => mask.remove(), 180);
	};
	mask.addEventListener('click', (event) => {
		if (event.target === mask || event.target.closest('[data-close]')) close();
	});
	document.body.appendChild(mask);
	mountBackgroundControls(mask.querySelector('[data-panel]'));
	requestAnimationFrame(() => mask.classList.add('visible'));
}
