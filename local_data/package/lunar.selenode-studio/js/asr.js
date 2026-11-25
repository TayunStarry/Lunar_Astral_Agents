// ===== 语音转写：/agent/audio/transcriptions =====

import { studio } from './api.js';
import {
    $, copyText, readFileAsDataUrl, setBusy, showToast,
} from './shared.js';

const asrFileInput = $('#asrFileInput');
const asrPick = $('#asrPick');
const asrFileMeta = $('#asrFileMeta');
const asrFileName = $('#asrFileName');
const asrFileClear = $('#asrFileClear');
const asrAudio = $('#asrAudio');
const asrFormat = $('#asrFormat');
const asrTranscribe = $('#asrTranscribe');
const asrClear = $('#asrClear');
const asrCopy = $('#asrCopy');
const asrResult = $('#asrResult');
const asrMeta = $('#asrMeta');

const state = {
    file: null,
    base64: '',
    text: '',
    busy: false,
};

const FORMAT_BY_EXT = {
    wav: 'wav',
    mp3: 'mp3',
    m4a: 'm4a',
    flac: 'flac',
    ogg: 'ogg',
    opus: 'opus',
    aac: 'aac',
};

function setFile(file, dataUrl) {
    state.file = file;
    state.base64 = dataUrl.split(',')[1] || dataUrl;
    asrFileName.textContent = file.name;
    asrFileMeta.classList.remove('hidden');
    asrAudio.src = dataUrl;
    asrAudio.classList.remove('hidden');

    const ext = (file.name.split('.').pop() || '').toLowerCase();
    if (FORMAT_BY_EXT[ext]) asrFormat.value = FORMAT_BY_EXT[ext];
}

async function acceptFile(file) {
    if (!file) return;
    try {
        const dataUrl = await readFileAsDataUrl(file);
        setFile(file, dataUrl);
        showToast('音频已就绪', 'success');
    } catch (error) {
        showToast(error.message, 'error');
    }
}

function clearAll() {
    state.file = null;
    state.base64 = '';
    state.text = '';
    asrFileName.textContent = '未选择';
    asrFileMeta.classList.add('hidden');
    asrAudio.removeAttribute('src');
    asrAudio.classList.add('hidden');
    asrResult.innerHTML = `
        <div class="empty-state small">
            <i class="fas fa-text-slash"></i>
            <p>转写结果将在这里显示</p>
        </div>`;
    asrMeta.textContent = '统一引擎 ASR 在 CPU 槽位运行。';
    asrCopy.disabled = true;
}

async function transcribe() {
    if (state.busy) return;
    if (!state.base64) {
        showToast('请先选择音频文件', 'error');
        return;
    }

    state.busy = true;
    setBusy(asrTranscribe, true, '转写中');
    asrResult.innerHTML = `
        <div class="empty-state small">
            <span class="spinner"></span>
            <p>语音转写中…</p>
        </div>`;
    asrMeta.textContent = '正在调用统一引擎 ASR…';
    asrCopy.disabled = true;

    const startedAt = performance.now();
    try {
        const data = await studio.asr.transcribe({
            base64: state.base64,
            format: asrFormat.value,
        });
        state.text = data?.text ?? '';
        asrResult.textContent = state.text || '（转写结果为空）';
        asrCopy.disabled = !state.text;
        asrMeta.textContent = [
            state.file?.name,
            asrFormat.value,
            `${Math.round(performance.now() - startedAt)} ms`,
        ].filter(Boolean).join(' · ');
        showToast('转写完成', 'success');
    } catch (error) {
        state.text = '';
        asrResult.innerHTML = '';
        const card = document.createElement('div');
        card.className = 'error-card';
        card.textContent = error.message;
        asrResult.append(card);
        asrMeta.textContent = '转写失败';
        showToast(`转写失败：${error.message}`, 'error');
    } finally {
        state.busy = false;
        setBusy(asrTranscribe, false);
    }
}

export function initAsr() {
    asrPick.addEventListener('click', () => asrFileInput.click());
    asrFileInput.addEventListener('change', () => {
        acceptFile(asrFileInput.files[0]);
        asrFileInput.value = '';
    });

    asrFileClear.addEventListener('click', clearAll);
    asrClear.addEventListener('click', clearAll);
    asrTranscribe.addEventListener('click', transcribe);

    asrCopy.addEventListener('click', async () => {
        if (!state.text) return;
        try {
            await copyText(state.text);
            showToast('已复制转写文本', 'success');
        } catch (error) {
            showToast(`复制失败：${error.message}`, 'error');
        }
    });

    ['dragover', 'dragleave', 'drop'].forEach((eventName) => {
        asrPick.addEventListener(eventName, (event) => {
            event.preventDefault();
            asrPick.classList.toggle('dragover', eventName === 'dragover');
            if (eventName === 'drop') acceptFile(event.dataTransfer.files[0]);
        });
    });

    clearAll();
}
