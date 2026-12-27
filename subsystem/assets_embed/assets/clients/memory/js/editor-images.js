/**
 * 星月智能 · 记忆库 — 图片条目编辑区
 *
 * 图片上传到扁平的记忆库图片目录 multimedia/memory/，记录只保存 URL；
 * 保存时后端直接读取图片本体生成嵌入向量，不经过文本描述或通用应答。
 */

import { writeHashedFile } from '/assets/core/files.js';
import { isImageFile, mimeFromUrl, mimeOf } from './image-utils.js';
import { escapeHtml, resolveImageUrl, toast } from './ui.js';

const IMAGE_STORAGE_PREFIX = 'multimedia/memory/';

/**
 * 创建图片编辑区。
 * @param {{container:HTMLElement, mode:'create'|'edit', entry?:object, onValidityChange:Function}} options
 */
export function createImageEditor({ container, mode, entry, onValidityChange }) {
    const items = [];
    if (mode === 'edit' && entry?.url) {
        items.push({
            id: entry.id,
            name: '当前图片',
            mime: mimeFromUrl(entry.url),
            url: entry.url,
            content: entry.content || '',
            status: 'ready',
            error: '',
        });
    }

    container.innerHTML = `
        <div class="field">
            <div class="drop-zone" data-role="drop-zone" tabindex="0" role="button">
                <i class="fas fa-cloud-arrow-up"></i>
                <strong>${mode === 'edit' ? '点击替换图片' : '点击选择图片，或把图片拖到这里'}</strong>
                <span>${mode === 'edit' ? '单条图片记忆在编辑时只保留一张图片' : '支持一次上传多张图片，每张图片生成一条记忆'}</span>
            </div>
            <input type="file" accept="image/*" ${mode === 'edit' ? '' : 'multiple'} hidden data-role="file-input">
            <div class="image-list" data-role="image-list"></div>
            <span class="field-hint">图片保存到记忆库图片目录后，保存时由后端直接以图片本体生成嵌入向量，无需填写描述。</span>
        </div>
    `;

    const dropZone = container.querySelector('[data-role="drop-zone"]');
    const fileInput = container.querySelector('[data-role="file-input"]');
    const list = container.querySelector('[data-role="image-list"]');

    dropZone.addEventListener('click', () => fileInput.click());
    dropZone.addEventListener('keydown', (event) => {
        if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            fileInput.click();
        }
    });
    dropZone.addEventListener('dragover', (event) => {
        event.preventDefault();
        dropZone.classList.add('dragover');
    });
    dropZone.addEventListener('dragleave', () => dropZone.classList.remove('dragover'));
    dropZone.addEventListener('drop', (event) => {
        event.preventDefault();
        dropZone.classList.remove('dragover');
        addFiles(event.dataTransfer?.files);
    });
    fileInput.addEventListener('change', () => {
        addFiles(fileInput.files);
        fileInput.value = '';
    });
    list.addEventListener('click', handleListClick);

    function notifyValidity() {
        if (typeof onValidityChange === 'function') onValidityChange();
    }

    async function addFiles(fileList) {
        let files = Array.from(fileList || []).filter(isImageFile);
        if (files.length === 0) {
            toast('请选择图片文件', 'error');
            return;
        }
        if (mode === 'edit') {
            if (items.some((item) => item.status === 'uploading')) return;
            files = files.slice(0, 1);
        }
        for (const file of files) {
            const item = {
                name: file.name,
                mime: mimeOf(file),
                url: '',
                content: '',
                status: 'uploading',
                error: '',
            };
            if (mode === 'edit' && items.length > 0) {
                items.splice(0, items.length, item);
            } else {
                items.push(item);
            }
            render();
            try {
                const uploaded = await writeHashedFile(file, {
                    overwrite: true,
                    hashLength: 16,
                    prefix: IMAGE_STORAGE_PREFIX,
                });
                item.url = uploaded.url;
                item.status = 'ready';
                render();
            } catch (error) {
                item.status = 'failed';
                item.error = error.message;
                render();
                toast(`图片上传失败：${error.message}`, 'error');
            }
        }
    }

    function handleListClick(event) {
        const action = event.target.closest('[data-role="remove"]');
        if (!action) return;
        const card = action.closest('.image-item');
        const index = Number(card?.dataset.index);
        if (!Number.isInteger(index) || !items[index]) return;
        items.splice(index, 1);
        render();
    }

    function statusHtml(item) {
        if (item.status === 'uploading') {
            return '<span class="image-status"><span class="spinner"></span>上传中…</span>';
        }
        if (item.status === 'failed') {
            return `<span class="image-status error"><i class="fas fa-circle-exclamation"></i>${escapeHtml(item.error || '上传失败')}</span>`;
        }
        if (item.error) {
            return `<span class="image-status error"><i class="fas fa-circle-exclamation"></i>${escapeHtml(item.error)}</span>`;
        }
        return '<span class="image-status">图片已就绪</span>';
    }

    function itemHtml(item, index) {
        const thumb = item.url
            ? `<img src="${escapeHtml(resolveImageUrl(item.url))}" alt="${escapeHtml(item.name || '图片')}">`
            : '<div class="loading-state" style="min-height:88px"><span class="spinner"></span></div>';
        return `
            <div class="image-item" data-index="${index}">
                <div class="image-thumb">${thumb}</div>
                <div class="image-body">
                    <div class="image-name">${escapeHtml(item.name || '图片')}</div>
                    ${statusHtml(item)}
                </div>
                <button class="qq-iconbtn danger image-remove" type="button" data-role="remove" title="移除图片" aria-label="移除图片">
                    <i class="fas fa-xmark"></i>
                </button>
            </div>
        `;
    }

    function render() {
        list.innerHTML = items.map((item, index) => itemHtml(item, index)).join('');
        notifyValidity();
    }

    function validate() {
        if (items.length === 0) return '请至少上传一张图片';
        if (items.some((item) => item.status === 'uploading')) {
            return '图片还在上传，请稍候再保存';
        }
        if (items.some((item) => item.status === 'failed' || !item.url)) {
            return '有图片上传失败，请移除后重新上传';
        }
        return '';
    }

    function entries() {
        return items.map((item) => ({
            id: item.id,
            url: item.url,
            content: String(item.content || '').trim(),
        }));
    }

    render();
    return {
        count: () => items.length,
        validate,
        entries,
    };
}