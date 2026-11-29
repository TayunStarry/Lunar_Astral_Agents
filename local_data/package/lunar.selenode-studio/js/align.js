// ===== 歌词对齐：/agent/audio/alignments =====

import { studio } from './api.js';
import {
    $, copyText, dataUrlToBase64, formatBytes, readFileAsDataUrl, setBusy, showToast,
} from './shared.js';

const fileInput = $('#alignFileInput');
const pick = $('#alignPick');
const fileMeta = $('#alignFileMeta');
const fileName = $('#alignFileName');
const fileClear = $('#alignFileClear');
const preview = $('#alignAudio');
const text = $('#alignText');
const runButton = $('#alignRun');
const clear = $('#alignClear');
const result = $('#alignResult');
const summary = $('#alignSummary');
const copySrt = $('#alignCopySrt');
const copyJson = $('#alignCopyJson');

const state = {
    file: null,
    base64: '',
    busy: false,
    payload: null,
};

function renderFile() {
    if (!state.file) {
        fileMeta.classList.add('hidden');
        pick.classList.remove('hidden');
        fileName.textContent = '未选择';
        preview.classList.add('hidden');
        preview.removeAttribute('src');
        return;
    }
    fileName.textContent = `${state.file.name} · ${formatBytes(state.file.size)}`;
    fileMeta.classList.remove('hidden');
    pick.classList.add('hidden');
    preview.classList.remove('hidden');
    preview.src = state.file.dataUrl;
}

async function acceptFile(file) {
    if (!file) return;
    if (!/\.wav$/i.test(file.name) && file.type !== 'audio/wav') {
        showToast('歌词对齐只支持 WAV 整曲', 'error');
        return;
    }
    try {
        const dataUrl = await readFileAsDataUrl(file);
        state.file = { name: file.name, size: file.size, dataUrl };
        state.base64 = dataUrlToBase64(dataUrl);
        state.payload = null;
        renderFile();
        showToast('整曲已就绪', 'success');
    } catch (error) {
        showToast(error.message, 'error');
    }
}

function srtTime(seconds) {
    const value = Number.isFinite(seconds) ? Math.max(0, seconds) : 0;
    const ms = Math.round(value * 1000);
    const h = Math.floor(ms / 3600000);
    const m = Math.floor((ms % 3600000) / 60000);
    const s = Math.floor((ms % 60000) / 1000);
    const rest = ms % 1000;
    return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')},${String(rest).padStart(3, '0')}`;
}

function clock(seconds) {
    const value = Number.isFinite(seconds) ? Math.max(0, seconds) : 0;
    const m = Math.floor(value / 60);
    const s = value % 60;
    return m > 0 ? `${m}:${s.toFixed(2).padStart(5, '0')}` : `${s.toFixed(2)}s`;
}

function buildSrt(payload) {
    const lines = Array.isArray(payload?.lines) ? payload.lines : [];
    return lines.map((line, index) => {
        const start = Number.isFinite(line.start) ? line.start : 0;
        const end = Number.isFinite(line.end) ? Math.max(start + 0.2, line.end) : start + 0.2;
        return `${index + 1}\n${srtTime(start)} --> ${srtTime(end)}\n${line.text}\n`;
    }).join('\n');
}

function render(payload) {
    state.payload = payload;
    const lines = Array.isArray(payload?.lines) ? payload.lines : [];
    const words = Array.isArray(payload?.words) ? payload.words : [];

    const durationValue = Number.isFinite(payload?.duration) ? payload.duration : 0;
    summary.textContent = [
        `${lines.length} 句`,
        `${words.length} 字`,
        durationValue ? `演唱结束 ${clock(durationValue)}` : '',
        Number.isFinite(payload?.total_ms) ? `对齐耗时 ${Math.round(payload.total_ms)} ms` : '',
    ].filter(Boolean).join(' · ');

    result.innerHTML = '';
    if (!lines.length) {
        result.innerHTML = `
            <div class="empty-state small">
                <i class="fas fa-timeline"></i>
                <p>对齐没有返回句级时间轴</p>
                <span>检查歌词是否与整曲一致后重试</span>
            </div>`;
        return;
    }

    for (const line of lines) {
        const row = document.createElement('div');
        row.className = 'timeline-row';

        const time = document.createElement('span');
        time.className = 'timeline-time';
        time.textContent = `${clock(line.start)} → ${clock(line.end)}`;

        const label = document.createElement('span');
        label.className = 'timeline-text';
        label.textContent = line.text;

        const meta = document.createElement('span');
        meta.className = 'timeline-meta';
        meta.textContent = `${line.chars} 字`;

        row.append(time, label, meta);
        result.append(row);
    }

    if (words.length) {
        const foot = document.createElement('div');
        foot.className = 'timeline-foot';

        const tip = document.createElement('p');
        tip.className = 'hint-line';
        tip.textContent = '逐字时间戳（点击可定位到该字的起点）';

        const strip = document.createElement('div');
        strip.className = 'word-strip qq-scroll';
        for (const word of words) {
            const chip = document.createElement('span');
            chip.className = 'word-chip';
            chip.innerHTML = `<span>${word.text}</span><small>${Number(word.start).toFixed(2)}</small>`;
            chip.addEventListener('click', () => {
                if (!preview.src) return;
                preview.currentTime = Math.max(0, Number(word.start) || 0);
                preview.play().catch(() => {});
            });
            strip.append(chip);
        }
        foot.append(tip, strip);
        result.append(foot);
    }

    copySrt.disabled = lines.length === 0;
    copyJson.disabled = false;
}

async function run() {
    if (state.busy) return;
    if (!state.file) {
        showToast('请先选择整曲 WAV', 'error');
        return;
    }
    if (!text.value.trim()) {
        showToast('请填写歌词', 'error');
        text.focus();
        return;
    }

    state.busy = true;
    setBusy(runButton, true, '对齐中');
    summary.textContent = '整曲对齐中，CPU 上一次前向完成全部字…';
    try {
        const data = await studio.align.run({ base64: state.base64, text: text.value });
        render(data || {});
        showToast('对齐完成', 'success');
    } catch (error) {
        summary.textContent = '对齐失败';
        showToast(`对齐失败：${error.message}`, 'error');
    } finally {
        state.busy = false;
        setBusy(runButton, false);
    }
}

function reset() {
    if (state.busy) return;
    state.file = null;
    state.base64 = '';
    state.payload = null;
    text.value = '';
    renderFile();
    result.innerHTML = `
        <div class="empty-state small">
            <i class="fas fa-timeline"></i>
            <p>句级时间轴与逐字时间戳将在这里显示</p>
            <span>对齐耗时取决于整曲长度：CPU 上一次前向完成全部字</span>
        </div>`;
    summary.textContent = '上传整曲并填写歌词后开始对齐。';
    copySrt.disabled = true;
    copyJson.disabled = true;
}

export function initAlign() {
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

    copySrt.addEventListener('click', async () => {
        if (!state.payload) return;
        try {
            await copyText(buildSrt(state.payload));
            showToast('SRT 已复制', 'success');
        } catch (error) {
            showToast(error.message, 'error');
        }
    });

    copyJson.addEventListener('click', async () => {
        if (!state.payload) return;
        try {
            await copyText(JSON.stringify(state.payload, null, 2));
            showToast('JSON 已复制', 'success');
        } catch (error) {
            showToast(error.message, 'error');
        }
    });
}
