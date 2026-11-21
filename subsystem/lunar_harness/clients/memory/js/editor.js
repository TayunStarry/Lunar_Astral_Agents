/**
 * 星月智能 · 记忆库 — 统一内容录入 / 编辑窗口
 *
 * 文本与图片共用同一个弹窗；文本超过 512 字符时给出两个明确选择：
 * 自行修改，或调用后端 /memory/condense 自动精简。保存改写后的条目时，
 * 后端会基于新正文重新生成嵌入向量。
 */

import { memoryApi } from './api.js';
import { condenseText } from './general.js';
import { createImageEditor } from './editor-images.js';
import { CONTENT_LIMIT, countRunes } from './image-utils.js';
import { openModal, setButtonBusy, toast } from './ui.js';

/**
 * @param {{collection:string, entry?:object|null, onSaved?:Function}} options
 */
export function openEntryEditor({ collection, entry = null, onSaved }) {
    const mode = entry ? 'edit' : 'create';
    let type = entry?.type === 'image' || entry?.url ? 'image' : 'text';
    let imageEditor = null;
    let saving = false;

    const body = document.createElement('div');
    body.innerHTML = `
        <div class="editor-tabs" role="tablist" aria-label="内容类型">
            <button class="editor-tab" type="button" role="tab" data-type="text">
                <i class="fas fa-align-left"></i>文本
            </button>
            <button class="editor-tab" type="button" role="tab" data-type="image">
                <i class="fas fa-image"></i>图片
            </button>
        </div>
        <div class="editor-pane" data-pane="text">
            <div class="field">
                <label class="field-label" for="entry-text">文本内容</label>
                <textarea id="entry-text" class="text-area"
                    placeholder="输入一条记忆文本…"></textarea>
                <div class="field-meta">
                    <span class="counter" data-role="text-counter">0 / ${CONTENT_LIMIT}</span>
                    <span class="field-hint">单条内容最多 ${CONTENT_LIMIT} 字符</span>
                </div>
                <div class="limit-warning hidden" data-role="text-limit">
                    <p>内容超过 ${CONTENT_LIMIT} 字符。可以自行修改为简短版本，或交给通用应答自动精简。</p>
                    <button class="btn sm" type="button" data-role="text-focus">自行修改</button>
                    <button class="btn sm danger" type="button" data-role="text-condense">智能精简</button>
                </div>
            </div>
        </div>
        <div class="editor-pane" data-pane="image">
            <div data-role="image-editor"></div>
        </div>
        <div class="editor-error hidden" data-role="error"></div>
    `;

    const handle = openModal({
        title: mode === 'create' ? '新增条目' : '编辑条目',
        body,
        footer: `
            <button class="btn" type="button" data-role="cancel">取消</button>
            <button class="btn primary" type="button" data-role="save">
                <i class="fas fa-check"></i><span>保存</span>
            </button>
        `,
    });

    const textEl = body.querySelector('#entry-text');
    const textCounter = body.querySelector('[data-role="text-counter"]');
    const textLimit = body.querySelector('[data-role="text-limit"]');
    const imageContainer = body.querySelector('[data-role="image-editor"]');
    const errorEl = body.querySelector('[data-role="error"]');
    const saveButton = handle.footerEl.querySelector('[data-role="save"]');

    if (mode === 'edit' && type === 'text') {
        textEl.value = entry.content || '';
    }

    handle.footerEl.querySelector('[data-role="cancel"]').addEventListener('click', () => handle.close());
    saveButton.addEventListener('click', save);

    body.querySelectorAll('[data-type]').forEach((button) => {
        button.addEventListener('click', () => setType(button.dataset.type));
    });

    textEl.addEventListener('input', () => {
        updateTextMeta();
        updateSaveState();
    });
    body.querySelector('[data-role="text-focus"]').addEventListener('click', () => {
        textEl.focus();
        textEl.setSelectionRange(textEl.value.length, textEl.value.length);
    });
    body.querySelector('[data-role="text-condense"]').addEventListener('click', (event) => {
        condenseTextValue(event.currentTarget);
    });

    function ensureImageEditor() {
        if (imageEditor) return imageEditor;
        imageEditor = createImageEditor({
            container: imageContainer,
            mode,
            entry,
            getGuidance: () => imageContainer.querySelector('#image-guidance')?.value || '',
            onValidityChange: updateSaveState,
        });
        return imageEditor;
    }

    function setType(next) {
        if (saving) return;
        type = next;
        body.querySelectorAll('[data-type]').forEach((button) => {
            button.classList.toggle('active', button.dataset.type === next);
        });
        body.querySelectorAll('[data-pane]').forEach((pane) => {
            pane.classList.toggle('active', pane.dataset.pane === next);
        });
        if (next === 'image') ensureImageEditor();
        updateSaveState();
    }

    function updateTextMeta() {
        const count = countRunes(textEl.value);
        textCounter.textContent = `${count} / ${CONTENT_LIMIT}`;
        textCounter.classList.toggle('over', count > CONTENT_LIMIT);
        textLimit.classList.toggle('hidden', count <= CONTENT_LIMIT);
    }

    async function condenseTextValue(button) {
        const source = textEl.value.trim();
        if (!source) {
            showError('请先输入需要精简的文本');
            return;
        }
        setButtonBusy(button, true, '精简中…');
        try {
            const result = await condenseText(source, CONTENT_LIMIT);
            textEl.value = result;
            updateTextMeta();
            updateSaveState();
            if (countRunes(result) > CONTENT_LIMIT) {
                toast('精简结果仍超过 512 字符，请手动修改', 'error');
            } else {
                toast('已由智能精简', 'success');
            }
        } catch (error) {
            toast(`精简失败：${error.message}`, 'error');
        } finally {
            setButtonBusy(button, false);
        }
    }

    function updateSaveState() {
        if (!saveButton) return;
        let reason = '';
        if (type === 'text') {
            const text = textEl.value.trim();
            if (!text) reason = '请输入文本内容';
            else if (countRunes(text) > CONTENT_LIMIT) reason = `内容超过 ${CONTENT_LIMIT} 字符`;
        } else if (!imageEditor) {
            reason = '请先选择图片';
        } else {
            reason = imageEditor.validate();
        }
        saveButton.disabled = Boolean(reason) || saving;
        saveButton.title = reason || '';
    }

    function showError(message) {
        errorEl.textContent = message;
        errorEl.classList.remove('hidden');
    }

    function hideError() {
        errorEl.textContent = '';
        errorEl.classList.add('hidden');
    }

    async function save() {
        if (saving) return;
        hideError();
        if (type === 'text') {
            const text = textEl.value.trim();
            if (!text) {
                showError('请输入文本内容');
                return;
            }
            if (countRunes(text) > CONTENT_LIMIT) {
                showError(`内容超过 ${CONTENT_LIMIT} 字符，请自行修改或交给智能精简`);
                return;
            }
            saving = true;
            updateSaveState();
            setButtonBusy(saveButton, true, '保存中…');
            try {
                if (mode === 'edit') {
                    await memoryApi.updateEntry({ collection, id: entry.id, content: text, url: '' });
                    toast('条目已更新，嵌入向量已重新生成', 'success');
                } else {
                    await memoryApi.createEntry({ collection, content: text, url: '' });
                    toast('条目已新增', 'success');
                }
                handle.close();
                onSaved?.();
            } catch (error) {
                saving = false;
                setButtonBusy(saveButton, false);
                updateSaveState();
                showError(`保存失败：${error.message}`);
            }
            return;
        }

        ensureImageEditor();
        const error = imageEditor.validate();
        if (error) {
            showError(error);
            return;
        }
        const entries = imageEditor.entries();
        let created = 0;
        saving = true;
        updateSaveState();
        setButtonBusy(saveButton, true, '保存中…');
        try {
            if (mode === 'edit') {
                const first = entries[0];
                await memoryApi.updateEntry({
                    collection,
                    id: entry.id,
                    content: first.content,
                    url: first.url,
                });
                toast('条目已更新，嵌入向量已重新生成', 'success');
            } else {
                for (const item of entries) {
                    await memoryApi.createEntry({ collection, content: item.content, url: item.url });
                    created += 1;
                }
                toast(`已新增 ${created} 条记忆`, 'success');
            }
            handle.close();
            onSaved?.();
        } catch (saveError) {
            if (created > 0) {
                handle.close();
                onSaved?.();
                toast(`已保存 ${created} 条，其余保存失败：${saveError.message}`, 'error');
                return;
            }
            saving = false;
            setButtonBusy(saveButton, false);
            updateSaveState();
            showError(`保存失败：${saveError.message}`);
        }
    }

    setType(type);
    updateTextMeta();
    updateSaveState();
    if (type === 'text') {
        textEl.focus();
        textEl.setSelectionRange(textEl.value.length, textEl.value.length);
    }
}
