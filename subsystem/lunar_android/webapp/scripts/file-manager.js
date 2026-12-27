/**
 * 安卓端待发送附件管理器
 *
 * 规则与主控端 / 访客端一致：图片、视频、文本与其他文件经 /file/write 落盘，
 * 音频以 base64 内联下发。浮动气泡与抽帧由共享 /assets/core/pending-files.js
 * 提供，这里只负责选择、删除与信封转换。
 */

import {
	getFileCategory,
	fileToRawBase64,
	getAudioFormat
} from './files.js';
import {
	createFilePreview,
	revokeAllFilePreviews,
	revokeFilePreview,
	renderPendingFileBubbles
} from '/assets/core/pending-files.js';
import { saveFile } from './fetch.js';
import { imageEnvelope, videoEnvelope, audioEnvelope, fileEnvelope } from '/assets/core/media.js';

export class FilePreviewManager {
	/** @type {Array<{file: File, url: string, type: string, name: string}>} */
	previews = [];

	/**
	 * @param {HTMLElement} previewArea
	 * @param {(message:string)=>void} showError
	 * @param {()=>void} onChange
	 */
	constructor(previewArea, showError, onChange) {
		this.previewArea = previewArea;
		this.showError = showError;
		this.onChange = onChange;
	}

	handleFileSelect(files) {
		for (const file of files || []) this.previews.push(createFilePreview(file));
		this.renderFilePreviews();
		this.onChange?.();
	}

	renderFilePreviews() {
		renderPendingFileBubbles(this.previewArea, this.previews, {
			onRemove: preview => this.removeFilePreview(preview)
		});
		this.previewArea.hidden = this.previews.length === 0;
	}

	removeFilePreview(preview) {
		const index = this.previews.indexOf(preview);
		if (index > -1) this.previews.splice(index, 1);
		revokeFilePreview(preview);
		this.renderFilePreviews();
		this.onChange?.();
	}

	clearFilePreviews() {
		revokeAllFilePreviews(this.previews);
		this.previews = [];
		this.renderFilePreviews();
		this.onChange?.();
	}

	/** 上传附件；音频不上传，保留 base64 发送 */
	async processFileUpload(preview) {
		const category = getFileCategory(preview.file);
		if (category === 'audio') {
			return {
				fileUrl: null,
				category,
				fileName: preview.name,
				fileSize: preview.file.size
			};
		}
		const saved = await saveFile(preview.file, true);
		const relative = String(saved.rel_path || saved.filename || '');
		return {
			fileUrl: `${window.location.origin}/file/read/${relative}`,
			category,
			fileName: preview.name,
			fileSize: preview.file.size
		};
	}

	/** 附件结果 → 六类内容信封 */
	async buildFileContentBlocks(results) {
		const blocks = [];
		for (const result of results) {
			const preview = this.previews.find(item => item.name === result.fileName);
			const sourceFile = preview?.file || { name: result.fileName, type: '', size: result.fileSize };

			if (result.category === 'audio') {
				if (!preview) continue;
				try {
					const base64 = await fileToRawBase64(preview.file);
					blocks.push(audioEnvelope(preview.file, base64, getAudioFormat(preview.file)));
				} catch {
					this.showError?.(`无法读取音频 ${result.fileName}`);
				}
				continue;
			}

			if (result.category === 'image') {
				blocks.push(await imageEnvelope(sourceFile, result.fileUrl));
			} else if (result.category === 'video') {
				blocks.push(videoEnvelope(sourceFile, result.fileUrl));
			} else {
				blocks.push(fileEnvelope(sourceFile, result.fileUrl));
			}
		}
		return blocks;
	}
}
