/**
 * 星月智能 · 记忆库 — 图片条目编辑区
 *
 * 上传只保存 URL；文本向量描述由「通用应答」生成，超长精简走后端 /memory/condense，
 * 也允许用户输入参考方向后重新生成，或手动修改。
 */

import { writeHashedFile } from '/assets/core/files.js';
import { condenseText, describeImage } from './general.js';
import { CONTENT_LIMIT, countRunes, isImageFile, mimeFromUrl, mimeOf } from './image-utils.js';
import { escapeHtml, resolveImageUrl, setButtonBusy, toast } from './ui.js';

/**
 * 创建图片编辑区。
 * @param {{container:HTMLElement, mode:'create'|'edit', entry?:object, getGuidance:Function, onValidityChange:Function}} options
 */
export function createImageEditor({ container, mode, entry, getGuidance, onValidityChange }) {
    const items = [];
    if (mode === 'edit' && entry?.url) {
        items.push({
            id: entry.id,
            name: '当前图片',
            mime: mimeFromUrl(entry.url),
            url: entry.url,
            description: entry.content || '',
            status: 'ready',
            error: '',
        });
    }

    container.innerHTML = `
        <div class="field">
            <label class="field-label" for="image-guidance">参考描述方向（可选）</label>
            <input id="image-guidance" class="text-input" type="text"
                placeholder="例如：重点描述人物衣着与表情、只提取画面文字…" autocomplete="off">
            <span class="field-hint">留空时由通用应答按常规方式描述；填写后会作为描述方向与侧重点。</span>
        </div>
        <div class="drop-zone" data-role="drop-zone" tabindex="0" role="button">
            <i class="fas fa-cloud-arrow-up"></i>
            <strong>${mode === 'edit' ? '点击替换图片' : '点击选择图片，或把图片拖到这里'}</strong>
            <span>${mode === 'edit' ? '单条图片记忆在编辑时只保留一张图片' : '支持一次上传多张图片，每张图片生成一条记忆'}</span>
        </div>
        <input type="file" accept="image/*" ${mode === 'edit' ? '' : 'multiple'} hidden data-role="file-input">
        <div class="image-list" data-role="image-list"></div>
    `;

    const dropZone = container.querySelector('[data-role="drop-zone"]');
    const fileInput = container.querySelector('[data-role="file-input"]');
    const list = container.querySelector('[data-role="image-list"]');
    const guidanceInput = container.querySelector('#image-guidance');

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
    list.addEventListener('input', handleDescriptionInput);
    list.addEventListener('click', handleListClick);

    function notifyValidity() {
        if (typeof onValidityChange === 'function') onValidityChange();
    }

    async function addFiles(fileList) {
        const files = Array.from(fileList || []).filter(isImageFile);
        if (files.length === 0) {
            toast('请选择图片文件', 'error');
            return;
        }
        for (const file of files) {
            if (mode === 'edit' && items.length >= 1) {
                toast('编辑单条图片记忆时只能保留一张图片，请先移除当前图片', 'error');
                break;
            }
            const item = {
                name: file.name,
                mime: mimeOf(file),
                url: '',
                description: '',
                status: 'uploading',
                error: '',
            };
            items.push(item);
            render();
            try {
                const uploaded = await writeHashedFile(file, { overwrite: true, hashLength: 16 });
                item.url = `${window.location.origin}${uploaded.url}`;
                item.description = '';
                item.status = 'ready';
                render();
                await generate(item);
            } catch (error) {
                item.status = 'failed';
                item.error = error.message;
                render();
                toast(`图片上传失败：${error.message}`, 'error');
            }
        }
    }

    async function generate(item) {
        if (!item?.url || item.status === 'uploading' || item.status === 'generating') return;
        item.status = 'generating';
        item.error = '';
        render();
        try {
            const description = await describeImage({
                url: item.url,
                mime: item.mime,
                name: item.name,
                guidance: guidanceInput.value,
            });
            item.description = description;
            item.status = 'ready';
            render();
        } catch (error) {
            item.status = 'ready';
            item.error = `描述生成失败：${error.message}`;
            render();
            toast(`描述生成失败：${error.message}`, 'error');
        }
    }

    function handleDescriptionInput(event) {
        const textarea = event.target.closest('[data-role="desc"]');
        if (!textarea) return;
        const card = textarea.closest('.image-item');
        const item = items[Number(card?.dataset.index)];
        if (!item) return;
        item.description = textarea.value;
        updateItemCounter(card, item);
        notifyValidity();
    }

    function handleListClick(event) {
        const action = event.target.closest('[data-role]');
        if (!action) return;
        const card = action.closest('.image-item');
        const index = Number(card?.dataset.index);
        const item = items[index];
        if (!item) return;
        const role = action.dataset.role;
        if (role === 'remove') {
            items.splice(index, 1);
            render();
            notifyValidity();
            return;
        }
        if (role === 'regenerate') {
            generate(item);
            return;
        }
        if (role === 'focus') {
            card.querySelector('[data-role="desc"]')?.focus();
            return;
        }
        if (role === 'condense') {
            condenseItem(item, card, action);
        }
    }

    async function condenseItem(item, card, button) {
        if (item.status === 'generating' || item.status === 'uploading') return;
        setButtonBusy(button, true, '精简中…');
        try {
            const result = await condenseText(item.description, CONTENT_LIMIT);
            item.description = result;
            render();
            if (countRunes(result) > CONTENT_LIMIT) {
                toast('精简结果仍超过 512 字符，请手动修改', 'error');
            } else {
                toast('已由智能精简', 'success');
            }
            notifyValidity();
        } catch (error) {
            setButtonBusy(button, false);
            toast(`精简失败：${error.message}`, 'error');
        }
    }

    function updateItemCounter(card, item) {
        const count = countRunes(item.description);
        const counter = card.querySelector('.desc-counter');
        if (counter) {
            counter.textContent = `${count} / ${CONTENT_LIMIT}`;
            counter.classList.toggle('over', count > CONTENT_LIMIT);
        }
        card.querySelector('[data-role="limit"]')?.classList.toggle('hidden', count <= CONTENT_LIMIT);
    }

    function statusHtml(item) {
        if (item.status === 'uploading') {
            return '<span class="image-status"><span class="spinner"></span>上传中…</span>';
        }
        if (item.status === 'generating') {
            return '<span class="image-status"><span class="spinner"></span>通用应答正在生成描述…</span>';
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
        const count = countRunes(item.description);
        const over = count > CONTENT_LIMIT;
        const busy = item.status === 'uploading' || item.status === 'generating';
        const thumb = item.url
            ? `<img src="${escapeHtml(resolveImageUrl(item.url))}" alt="${escapeHtml(item.name || '图片')}">`
            : '<div class="loading-state" style="min-height:96px"><span class="spinner"></span></div>';
        return `
            <div class="image-item" data-index="${index}">
                <div class="image-thumb">${thumb}</div>
                <div class="image-body">
                    <div class="image-name">${escapeHtml(item.name || '图片')}</div>
                    <textarea class="text-area image-desc" data-role="desc"
                        placeholder="图片描述由通用应答生成，也可以手动修改…">${escapeHtml(item.description)}</textarea>
                    <div class="field-meta">
                        <span class="counter desc-counter${over ? ' over' : ''}">${count} / ${CONTENT_LIMIT}</span>
                        ${statusHtml(item)}
                    </div>
                    <div class="image-tools">
                        <button class="link-btn" type="button" data-role="regenerate" ${busy ? 'disabled' : ''}>
                            <i class="fas fa-wand-magic-sparkles"></i> 按当前方向重新生成描述
                        </button>
                    </div>
                    <div class="limit-warning${over ? '' : ' hidden'}" data-role="limit">
                        <p>描述超过 ${CONTENT_LIMIT} 字符。可以自行修改为简短版本，或交给通用应答自动精简。</p>
                        <button class="qq-btn sm" type="button" data-role="focus">自行修改</button>
                        <button class="qq-btn sm danger" type="button" data-role="condense">智能精简</button>
                    </div>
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
        if (items.some((item) => item.status === 'uploading' || item.status === 'generating')) {
            return '图片还在上传或生成描述，请稍候再保存';
        }
        if (items.some((item) => item.status === 'failed' || !item.url)) {
            return '有图片上传失败，请移除后重新上传';
        }
        const empty = items.find((item) => !String(item.description || '').trim());
        if (empty) return '请为每张图片生成或填写文本描述';
        const over = items.find((item) => countRunes(item.description) > CONTENT_LIMIT);
        if (over) return `有图片描述超过 ${CONTENT_LIMIT} 字符，请精简或手动修改`;
        return '';
    }

    function entries() {
        return items.map((item) => ({
            id: item.id,
            url: item.url,
            content: String(item.description || '').trim(),
        }));
    }

    render();
    return {
        count: () => items.length,
        validate,
        entries,
        focusGuidance: () => guidanceInput.focus(),
    };
}
