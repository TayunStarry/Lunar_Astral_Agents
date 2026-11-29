// ===== 人声分离：/agent/audio/separations =====

import { studio } from './api.js';
import {
    $, dataUrlToBase64, downloadBlob, formatBytes, readFileAsDataUrl, setBusy, showToast,
} from './shared.js';

const fileInput = $('#sepFileInput');
const pick = $('#sepPick');
const fileMeta = $('#sepFileMeta');
const fileName = $('#sepFileName');
const fileClear = $('#sepFileClear');
const source = $('#sepAudio');
const runButton = $('#sepRun');
const clear = $('#sepClear');
const resultAudio = $('#sepResultAudio');
const download = $('#sepDownload');
const meta = $('#sepMeta');

const state = {
    file: null,
    base64: '',
    busy: false,
    url: '',
};

function renderFile() {
    if (!state.file) {
        fileMeta.classList.add('hidden');
        pick.classList.remove('hidden');
        fileName.textContent = '未选择';
        source.classList.add('hidden');
        source.removeAttribute('src');
        return;
    }
    fileName.textContent = `${state.file.name} · ${formatBytes(state.file.size)}`;
    fileMeta.classList.remove('hidden');
    pick.classList.add('hidden');
    source.classList.remove('hidden');
    source.src = state.file.dataUrl;
}

async function acceptFile(file) {
    if (!file) return;
    if (!/\.wav$/i.test(file.name) && file.type !== 'audio/wav') {
        showToast('人声分离只支持 WAV 整曲', 'error');
        return;
    }
    try {
        const dataUrl = await readFileAsDataUrl(file);
        state.file = { name: file.name, size: file.size, dataUrl };
        state.base64 = dataUrlToBase64(dataUrl);
        renderFile();
        showToast('整曲已就绪', 'success');
    } catch (error) {
        showToast(error.message, 'error');
    }
}

function baseName(name) {
    return String(name || '').replace(/\.wav$/i, '');
}

async function run() {
    if (state.busy) return;
    if (!state.file) {
        showToast('请先选择整曲 WAV', 'error');
        return;
    }

    state.busy = true;
    setBusy(runButton, true, '分离中');
    meta.textContent = '分离中，CPU 逐帧推理整曲…';
    try {
        const data = await studio.separate.run({
            base64: state.base64,
            name: baseName(state.file.name),
        });
        state.url = data?.url || '';
        if (!state.url) throw new Error('响应中没有音轨地址');
        resultAudio.src = `${state.url}?t=${Date.now()}`;
        download.disabled = false;
        resultAudio.play().catch(() => {});

        meta.textContent = [
            data.duration_seconds ? `${data.duration_seconds.toFixed(1)} s` : '',
            data.sample_rate ? `${data.sample_rate} Hz` : '',
            '单声道人声',
        ].filter(Boolean).join(' · ');
        showToast('人声轨已生成', 'success');
    } catch (error) {
        meta.textContent = '分离失败';
        showToast(`分离失败：${error.message}`, 'error');
    } finally {
        state.busy = false;
        setBusy(runButton, false);
    }
}

function reset() {
    if (state.busy) return;
    state.file = null;
    state.base64 = '';
    state.url = '';
    renderFile();
    resultAudio.removeAttribute('src');
    resultAudio.load();
    download.disabled = true;
    meta.textContent = '尚未分离';
}

export function initSeparate() {
    pick.addEventListener('click', () => fileInput.click());
    fileInput.addEventListener('change', () => {
        acceptFile(fileInput.files[0]);
        fileInput.value = '';
    });
    fileClear.addEventListener('click', () => {
        state.file = null;
        state.base64 = '';
        renderFile();
    });

    ['dragover', 'dragleave', 'drop'].forEach((eventName) => {
        pick.addEventListener(eventName, (event) => {
            event.preventDefault();
            pick.classList.toggle('dragover', eventName === 'dragover');
            if (eventName === 'drop') acceptFile(event.dataTransfer.files[0]);
        });
    });

    runButton.addEventListener('click', run);
    clear.addEventListener('click', reset);

    download.addEventListener('click', async () => {
        if (!state.url) return;
        try {
            const response = await fetch(state.url);
            const blob = await response.blob();
            downloadBlob(blob, `selenode_vocals_${Date.now()}.wav`);
        } catch (error) {
            showToast(`下载失败：${error.message}`, 'error');
        }
    });
}
