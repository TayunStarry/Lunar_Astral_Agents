/**
 * 移动端文件能力：分类、大小、音频格式与 base64 来自共享层，
 * 待发送附件的预览对象与气泡见 shared 的 core/pending-files.js；
 * 这里只保留移动端独有的大小显示约定。
 */
import {
	getFileCategory as sharedGetFileCategory,
	getAudioFormat as sharedGetAudioFormat,
	formatFileSize as sharedFormatFileSize
} from '/assets/core/files.js';

export { fileToRawBase64 } from '/assets/core/utils.js';

/** 移动端沿用两位小数、不取整的显示习惯 */
export function formatFileSize(bytes) {
	return sharedFormatFileSize(bytes, { precision: 2, compact: false });
}

export const getFileCategory = sharedGetFileCategory;
export const getAudioFormat = sharedGetAudioFormat;
