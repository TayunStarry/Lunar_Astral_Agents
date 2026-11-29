import {
    getFileCategory,
    fileToRawBase64,
    getAudioFormat,
} from './file.js';
import {
    createFilePreview,
    revokeAllFilePreviews,
    revokeFilePreview,
    renderPendingFileBubbles,
} from '/assets/core/pending-files.js';
import { saveFile } from './fetch.js';
import { imageEnvelope, videoEnvelope, audioEnvelope, fileEnvelope } from '/assets/core/media.js';

/**
 * 待发送附件管理器
 *
 * 负责移动端文件的选择、删除与上传，以及把附件转换为六类内容信封
 * （与电脑端 send.js 规则一致）。浮动气泡的 DOM 与视频抽帧由共享模块
 * assets/core/pending-files.js 提供，桌面端使用同一份实现。
 */
export class FilePreviewManager {
    /** @type {Array<{file: File, url: string, type: string, name: string}>} 待发送附件预览 */
    previews = [];
    previewArea = null;
    showError = null;
    /** 附件数量变化回调（用于切换发送 / 文件按钮） */
    onChange = null;

    /**
     * @param {HTMLElement} previewArea - 悬浮气泡预览区 DOM 元素
     * @param {(msg: string) => void} showError - 错误提示回调
     * @param {() => void} onChange - 附件变化回调
     */
    constructor(previewArea, showError, onChange) {
        this.previewArea = previewArea;
        this.showError = showError;
        this.onChange = onChange;
    }

    /** 处理文件选择：生成预览对象并重绘共享气泡 */
    handleFileSelect(files) {
        for (const file of files) {
            this.previews.push(createFilePreview(file));
        }
        this.renderFilePreviews();
        if (this.onChange) this.onChange();
    }

    /** 用共享实现重绘全部待发送附件气泡 */
    renderFilePreviews() {
        renderPendingFileBubbles(this.previewArea, this.previews, {
            onRemove: preview => this.removeFilePreview(preview),
        });
    }

    /** 移除单个附件气泡并释放 blob URL */
    removeFilePreview(preview) {
        const index = this.previews.indexOf(preview);
        if (index > -1) {
            this.previews.splice(index, 1);
        }
        revokeFilePreview(preview);
        this.renderFilePreviews();
        if (this.onChange) this.onChange();
    }

    /** 清空全部附件气泡 */
    clearFilePreviews() {
        revokeAllFilePreviews(this.previews);
        this.previews = [];
        this.renderFilePreviews();
        if (this.onChange) this.onChange();
    }

    /**
     * 上传附件并返回处理结果
     *
     * 音频文件不上传服务器（后续以 base64 直接嵌入消息）；
     * 图片、视频、文本与其他文件统一经 /file/write 保存，按内容哈希落盘，
     * 随后以对应信封下发，句柄由服务端统一生成。
     */
    async processFileUpload(preview) {
        const category = getFileCategory(preview.file);

        if (category === 'audio') {
            return {
                fileUrl: null,
                category,
                fileName: preview.name,
                fileSize: preview.file.size,
                previewUrl: URL.createObjectURL(preview.file),
            };
        }

        const saveResult = await saveFile(preview.file, true);
        // 读取地址以服务端实际落点为准：rel_path 含 multimedia/ 等存储根，
        // filename 只是裸文件名，不能用作读取地址（拼进 /file/read/ 会 404）。
        const rel = String(saveResult.rel_path || saveResult.filename || '');
        return {
            fileUrl: `${window.location.origin}/file/read/${rel}`,
            category,
            fileName: preview.name,
            fileSize: preview.file.size,
        };
    }

    /**
     * 构建消息内容项
     *
     * 规则与电脑端一致：
     * - 图片 → image_static / image_animated；视频 → video（句柄由服务端生成）
     * - 音频 → audio（data URI 内联下发，服务端转写，不落盘）
     * - 文本 / 其他文件 → file 信封（name / bytes 保留原始文件名与大小）
     *
     * @param {Array<object>} fileResults - processFileUpload 的结果列表
     * @returns {Promise<Array<object>>} 内容块数组
     */
    async buildFileContentBlocks(fileResults) {
        const contentBlocks = [];

        for (const res of fileResults) {
            const preview = this.previews.find(p => p.name === res.fileName);
            const sourceFile = preview?.file || { name: res.fileName, type: '', size: res.fileSize };

            if (res.category === 'audio') {
                if (!preview) continue;
                try {
                    const base64Data = await fileToRawBase64(preview.file);
                    const audioFormat = getAudioFormat(preview.file);
                    contentBlocks.push(audioEnvelope(preview.file, base64Data, audioFormat));
                } catch (err) {
                    this.showError?.(`无法读取音频 ${res.fileName}`);
                }
                continue;
            }

            if (res.category === 'image') {
                contentBlocks.push(await imageEnvelope(sourceFile, res.fileUrl));
            }
            else if (res.category === 'video') {
                contentBlocks.push(videoEnvelope(sourceFile, res.fileUrl));
            }
            else {
                contentBlocks.push(fileEnvelope(sourceFile, res.fileUrl));
            }
        }

        return contentBlocks;
    }
}
