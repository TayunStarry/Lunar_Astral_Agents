// ===== 对话框：/agent/chat/completions =====
// 支持纯文本与图片信封（image_static / data URI），消息只在当前页面内保存。

import { studio } from './api.js';
import { $, parseJsonObject, readFileAsDataUrl, setBusy, showToast } from './shared.js';

const chatStream = $('#chatStream');
const chatInput = $('#chatInput');
const chatSend = $('#chatSend');
const chatAttach = $('#chatAttach');
const chatImageInput = $('#chatImageInput');
const chatClear = $('#chatClear');
const chatAttachments = $('#chatAttachments');
const chatSystem = $('#chatSystem');
const chatParams = $('#chatParams');

const state = {
    messages: [],
    metas: [],
    pendingImages: [],
    typing: false,
    lastError: '',
};

function emptyState() {
    return `
        <div class="empty-state" id="chatEmpty">
            <i class="fas fa-comments"></i>
            <p>向统一推理引擎发起一次对话</p>
            <span>可附加图片作为多模态输入；消息只在当前页面内保存。</span>
        </div>`;
}

function splitContent(content) {
    if (typeof content === 'string') return { text: content, images: [] };
    if (!Array.isArray(content)) return { text: '', images: [] };
    const texts = [];
    const images = [];
    for (const item of content) {
        if (!item || typeof item !== 'object') continue;
        if (item.type === 'text' && typeof item.text === 'string') texts.push(item.text);
        if (item.type === 'image_static' && item.image_static) {
            images.push({
                url: item.image_static.url || '',
                name: item.image_static.name || 'image',
            });
        }
    }
    return { text: texts.join('\n'), images };
}

function buildMessage(message, meta) {
    const wrapper = document.createElement('div');
    wrapper.className = `message ${message.role === 'user' ? 'user' : 'assistant'}`;

    const avatar = document.createElement('div');
    avatar.className = 'message-avatar';
    avatar.innerHTML = message.role === 'user'
        ? '<i class="fas fa-user"></i>'
        : '<i class="fas fa-moon"></i>';
    wrapper.append(avatar);

    const body = document.createElement('div');
    body.className = 'message-body';

    const metaRow = document.createElement('div');
    metaRow.className = 'message-meta';
    const roleLabel = message.role === 'user' ? '你' : '月枢';
    const parts = [roleLabel];
    if (meta && meta.model) parts.push(meta.model);
    if (meta && meta.finishReason) parts.push(`finish: ${meta.finishReason}`);
    if (meta && Number.isFinite(meta.elapsedMs)) parts.push(`${Math.round(meta.elapsedMs)} ms`);
    metaRow.textContent = parts.join(' · ');
    body.append(metaRow);

    const bubble = document.createElement('div');
    bubble.className = 'message-bubble';

    const { text, images } = splitContent(message.content);
    if (images.length) {
        const strip = document.createElement('div');
        strip.className = 'message-attachments';
        for (const image of images) {
            const img = document.createElement('img');
            img.src = image.url;
            img.alt = image.name;
            strip.append(img);
        }
        bubble.append(strip);
    }
    if (text) {
        const textNode = document.createElement('div');
        textNode.textContent = text;
        bubble.append(textNode);
    }
    if (!text && !images.length) {
        const textNode = document.createElement('div');
        textNode.textContent = '（空消息）';
        bubble.append(textNode);
    }
    body.append(bubble);

    if (meta && meta.reasoning) {
        const details = document.createElement('details');
        details.className = 'message-extra';
        const summary = document.createElement('summary');
        summary.textContent = '推理过程';
        const pre = document.createElement('pre');
        pre.textContent = meta.reasoning;
        details.append(summary, pre);
        body.append(details);
    }

    if (meta && Array.isArray(meta.toolCalls) && meta.toolCalls.length) {
        const details = document.createElement('details');
        details.className = 'message-extra';
        const summary = document.createElement('summary');
        summary.textContent = '工具调用';
        const pre = document.createElement('pre');
        pre.textContent = JSON.stringify(meta.toolCalls, null, 2);
        details.append(summary, pre);
        body.append(details);
    }

    wrapper.append(body);
    return wrapper;
}

function render() {
    chatStream.innerHTML = '';
    if (!state.messages.length) {
        chatStream.innerHTML = emptyState();
    } else {
        state.messages.forEach((message, index) => {
            chatStream.append(buildMessage(message, state.metas[index]));
        });
    }

    if (state.typing) {
        const wrapper = document.createElement('div');
        wrapper.className = 'message assistant';
        wrapper.innerHTML = `
            <div class="message-avatar"><i class="fas fa-moon"></i></div>
            <div class="message-body">
                <div class="message-meta">月枢</div>
                <div class="typing-bubble"><span class="spinner"></span><span>统一引擎推理中…</span></div>
            </div>`;
        chatStream.append(wrapper);
    }

    if (state.lastError) {
        const wrapper = document.createElement('div');
        wrapper.className = 'message assistant';
        wrapper.innerHTML = `
            <div class="message-avatar"><i class="fas fa-triangle-exclamation"></i></div>
            <div class="message-body">
                <div class="message-meta">月枢 · 错误</div>
                <div class="message-bubble"></div>
            </div>`;
        wrapper.querySelector('.message-bubble').textContent = state.lastError;
        chatStream.append(wrapper);
    }

    chatStream.scrollTop = chatStream.scrollHeight;
}

function renderPendingImages() {
    chatAttachments.innerHTML = '';
    if (!state.pendingImages.length) {
        chatAttachments.classList.add('hidden');
        return;
    }
    chatAttachments.classList.remove('hidden');
    state.pendingImages.forEach((image, index) => {
        const chip = document.createElement('div');
        chip.className = 'attachment-chip';
        const img = document.createElement('img');
        img.src = image.dataUrl;
        img.alt = image.name;
        const name = document.createElement('span');
        name.textContent = image.name;
        const remove = document.createElement('button');
        remove.type = 'button';
        remove.title = '移除';
        remove.innerHTML = '<i class="fas fa-xmark"></i>';
        remove.addEventListener('click', () => {
            state.pendingImages.splice(index, 1);
            renderPendingImages();
        });
        chip.append(img, name, remove);
        chatAttachments.append(chip);
    });
}

function buildUserContent(text) {
    if (!state.pendingImages.length) return text;
    const content = [];
    if (text) content.push({ type: 'text', text });
    for (const image of state.pendingImages) {
        content.push({
            type: 'image_static',
            image_static: {
                source: 'client_upload',
                url: image.dataUrl,
                mime: image.mime,
                name: image.name,
            },
        });
    }
    return content;
}

async function send() {
    if (state.typing) return;
    const text = chatInput.value.trim();
    if (!text && !state.pendingImages.length) {
        showToast('请输入消息或附加图片', 'error');
        chatInput.focus();
        return;
    }

    let extra = {};
    try {
        extra = parseJsonObject(chatParams.value, '附加请求参数');
    } catch (error) {
        showToast(error.message, 'error');
        return;
    }

    const userMessage = { role: 'user', content: buildUserContent(text) };
    state.messages.push(userMessage);
    state.metas.push(null);

    const requestMessages = [];
    const systemPrompt = chatSystem.value.trim();
    if (systemPrompt) requestMessages.push({ role: 'system', content: systemPrompt });
    requestMessages.push(...state.messages);

    chatInput.value = '';
    state.pendingImages = [];
    state.lastError = '';
    renderPendingImages();
    state.typing = true;
    setBusy(chatSend, true, '推理中');
    render();

    const startedAt = performance.now();
    try {
        const payload = { ...extra, messages: requestMessages };
        const data = await studio.chat(payload);
        const choice = data && Array.isArray(data.choices) ? data.choices[0] : null;
        if (!choice || !choice.message) {
            throw new Error(`响应缺少 choices[0].message：\n${JSON.stringify(data, null, 2)}`);
        }
        state.messages.push({ role: 'assistant', content: choice.message.content ?? '' });
        state.metas.push({
            model: data.model || '',
            reasoning: choice.message.reasoning_content || '',
            toolCalls: choice.message.tool_calls || null,
            finishReason: choice.finish_reason || '',
            elapsedMs: performance.now() - startedAt,
        });
    } catch (error) {
        state.lastError = error.message;
        showToast(`对话失败：${error.message}`, 'error');
    } finally {
        state.typing = false;
        setBusy(chatSend, false);
        render();
    }
}

function attachImages(files) {
    const list = Array.from(files || []).filter((file) => file.type.startsWith('image/'));
    if (!list.length) return;
    Promise.all(list.map(async (file) => {
        const dataUrl = await readFileAsDataUrl(file);
        return {
            dataUrl,
            mime: file.type || 'application/octet-stream',
            name: file.name,
        };
    })).then((images) => {
        state.pendingImages.push(...images);
        renderPendingImages();
    }).catch((error) => showToast(error.message, 'error'));
}

export function initChat() {
    chatSend.addEventListener('click', send);

    chatInput.addEventListener('keydown', (event) => {
        if (event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault();
            send();
        }
    });

    chatAttach.addEventListener('click', () => chatImageInput.click());
    chatImageInput.addEventListener('change', () => {
        attachImages(chatImageInput.files);
        chatImageInput.value = '';
    });

    chatClear.addEventListener('click', () => {
        state.messages = [];
        state.metas = [];
        state.pendingImages = [];
        state.typing = false;
        state.lastError = '';
        renderPendingImages();
        render();
        showToast('对话已清空', 'success');
    });

    chatInput.addEventListener('paste', (event) => {
        const items = Array.from(event.clipboardData?.items || []);
        const files = items
            .filter((item) => item.kind === 'file' && item.type.startsWith('image/'))
            .map((item) => item.getAsFile())
            .filter(Boolean);
        if (files.length) {
            event.preventDefault();
            attachImages(files);
        }
    });

    render();
}
