/**
 * 星月智能 · 桌面端 / 移动端共享的待发送附件气泡
 *
 * 输入区导入文件后，两端使用同一份浮动气泡实现：
 * - 图片 → 缩略图；视频 → 抽帧缩略图（失败时退回静音 video）；其他 → 类型图标
 * - 底部文件名、右上角移除按钮
 *
 * 本模块只负责预览对象与 DOM，不绑定任何端内全局状态：
 * 预览区的浮动定位 / 显隐由各端容器控制，移除动作由调用方注入。
 */
import { getFileCategory } from './files.js';

/** 非媒体附件的类型图标（Font Awesome） */
const TYPE_ICONS = {
	audio: 'fa-music',
	text: 'fa-file-alt',
	other: 'fa-file'
};

/**
 * 生成待发送附件预览对象
 * @param {File} file
 * @returns {{file:File, url:string, type:string, name:string}}
 */
export function createFilePreview(file) {
	return {
		file,
		url: URL.createObjectURL(file),
		type: getFileCategory(file),
		name: file.name
	};
}

/** 释放单个预览对象的 blob URL */
export function revokeFilePreview(preview) {
	if (preview && preview.url && preview.url.startsWith('blob:')) {
		URL.revokeObjectURL(preview.url);
	}
}

/** 释放全部预览对象的 blob URL */
export function revokeAllFilePreviews(previews) {
	(previews || []).forEach(revokeFilePreview);
}

/**
 * 抽取视频首帧缩略图（data URL）
 * @param {File} file
 * @returns {Promise<string>}
 */
export function getVideoThumbnail(file) {
	return new Promise((resolve, reject) => {
		const video = document.createElement('video');
		const objectUrl = URL.createObjectURL(file);
		video.preload = 'metadata';
		video.muted = true;
		video.onloadeddata = () => { video.currentTime = 1; };
		video.onseeked = () => {
			try {
				const canvas = document.createElement('canvas');
				canvas.width = video.videoWidth;
				canvas.height = video.videoHeight;
				const ctx = canvas.getContext('2d');
				if (!ctx) throw new Error('Failed to get video context');
				ctx.drawImage(video, 0, 0);
				resolve(canvas.toDataURL('image/jpeg'));
			} catch (error) {
				reject(error);
			} finally {
				URL.revokeObjectURL(objectUrl);
			}
		};
		video.onerror = () => {
			URL.revokeObjectURL(objectUrl);
			reject(new Error('Failed to load video'));
		};
		video.src = objectUrl;
	});
}

/** 构建类型图标 */
function buildTypeIcon(type) {
	const icon = document.createElement('i');
	icon.className = `fas ${TYPE_ICONS[type] || TYPE_ICONS.other} qq-file-bubble__icon`;
	return icon;
}

/**
 * 构建单个待发送附件气泡
 *
 * @param {{file?:File, url?:string, type:string, name:string}} preview
 * @param {{onRemove?: (preview:object) => void}} [options]
 * @returns {HTMLElement}
 */
export function buildPendingFileBubble(preview, { onRemove } = {}) {
	const bubble = document.createElement('div');
	bubble.className = 'qq-file-bubble';
	bubble.dataset.name = preview.name || '';

	if (preview.type === 'image' && preview.url) {
		const img = document.createElement('img');
		img.src = preview.url;
		img.alt = preview.name || '图片';
		bubble.appendChild(img);
	} else if (preview.type === 'video' && preview.url) {
		const video = document.createElement('video');
		video.src = preview.url;
		video.muted = true;
		video.playsInline = true;
		bubble.appendChild(video);
		if (preview.file) {
			getVideoThumbnail(preview.file)
				.then(thumbnail => {
					if (!bubble.isConnected) return;
					const img = document.createElement('img');
					img.src = thumbnail;
					img.alt = preview.name || '视频';
					bubble.insertBefore(img, video);
					video.hidden = true;
				})
				.catch(() => {
					// 抽帧失败时保留 video 元素本身
				});
		}
	} else {
		bubble.appendChild(buildTypeIcon(preview.type));
	}

	const label = document.createElement('div');
	label.className = 'qq-file-bubble__label';
	label.textContent = preview.name || '文件';
	bubble.appendChild(label);

	if (typeof onRemove === 'function') {
		const removeBtn = document.createElement('button');
		removeBtn.className = 'qq-file-bubble__remove';
		removeBtn.type = 'button';
		removeBtn.title = '移除';
		removeBtn.innerHTML = '<i class="fas fa-times"></i>';
		removeBtn.addEventListener('click', event => {
			event.stopPropagation();
			onRemove(preview);
		});
		bubble.appendChild(removeBtn);
	}

	return bubble;
}

/**
 * 渲染整个待发送附件气泡区（两端共用）
 *
 * @param {HTMLElement} container 气泡容器
 * @param {Array<object>} previews 预览对象列表
 * @param {{onRemove?: (preview:object, index:number) => void}} [options]
 */
export function renderPendingFileBubbles(container, previews, { onRemove } = {}) {
	if (!container) return;
	container.innerHTML = '';
	(previews || []).forEach((preview, index) => {
		container.appendChild(buildPendingFileBubble(preview, {
			onRemove: typeof onRemove === 'function' ? () => onRemove(preview, index) : undefined
		}));
	});
}
