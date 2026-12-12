/**
 * 安卓端文件能力：分类、大小、音频格式与 base64 来自共享层。
 */

import {
	getFileCategory as sharedGetFileCategory,
	getAudioFormat as sharedGetAudioFormat,
	formatFileSize as sharedFormatFileSize
} from '/assets/core/files.js';

export { fileToRawBase64 } from '/assets/core/utils.js';

/** 与移动端一致的两位小数、不取整显示 */
export function formatFileSize(bytes) {
	return sharedFormatFileSize(bytes, { precision: 2, compact: false });
}

export const getFileCategory = sharedGetFileCategory;
export const getAudioFormat = sharedGetAudioFormat;
