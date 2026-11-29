// ===== 音乐生成：/agent/music/generations =====

import { studio } from './api.js';
import { $, downloadBlob, setBusy, showToast } from './shared.js';

const caption = $('#musicCaption');
const lyrics = $('#musicLyrics');
const duration = $('#musicDuration');
const steps = $('#musicSteps');
const seed = $('#musicSeed');
const folder = $('#musicFolder');
const generate = $('#musicGenerate');
const clear = $('#musicClear');
const audio = $('#musicAudio');
const download = $('#musicDownload');
const meta = $('#musicMeta');

const state = {
    busy: false,
    url: '',
};

function numeric(input, fallback) {
    const value = Number(input.value);
    return Number.isFinite(value) ? value : fallback;
}

function setResult(data) {
    state.url = data?.url || '';
    if (!state.url) return;
    // 产物同名覆盖时浏览器可能复用旧缓存，带时间戳强制刷新。
    audio.src = `${state.url}?t=${Date.now()}`;
    download.disabled = false;

    const parts = [
        data.duration_seconds ? `${data.duration_seconds.toFixed(1)} s` : '',
        data.sample_rate ? `${data.sample_rate} Hz` : '',
        Number.isFinite(data.seed) ? `seed ${data.seed}` : '',
    ].filter(Boolean);
    meta.textContent = parts.join(' · ') || '生成完成';
}

async function run() {
    if (state.busy) return;
    if (!caption.value.trim()) {
        showToast('请填写音乐描述', 'error');
        caption.focus();
        return;
    }
    if (!lyrics.value.trim()) {
        showToast('请填写歌词', 'error');
        lyrics.focus();
        return;
    }

    state.busy = true;
    setBusy(generate, true, '生成中');
    meta.textContent = '整曲生成中，首次运行需要装载权重，通常需要数分钟…';

    try {
        const data = await studio.music.generate({
            caption: caption.value.trim(),
            lyrics: lyrics.value,
            duration: numeric(duration, 60),
            steps: numeric(steps, 30),
            seed: numeric(seed, -1),
            folder: folder.value.trim(),
        });
        setResult(data || {});
        showToast('整曲生成完成', 'success');
        audio.play().catch(() => {});
    } catch (error) {
        meta.textContent = '生成失败';
        showToast(`生成失败：${error.message}`, 'error');
    } finally {
        state.busy = false;
        setBusy(generate, false);
    }
}

function reset() {
    if (state.busy) return;
    caption.value = '';
    lyrics.value = '';
    duration.value = '60';
    steps.value = '30';
    seed.value = '-1';
    folder.value = '';
    state.url = '';
    audio.removeAttribute('src');
    audio.load();
    download.disabled = true;
    meta.textContent = '尚未生成';
}

export function initMusic() {
    generate.addEventListener('click', run);
    clear.addEventListener('click', reset);
    download.addEventListener('click', async () => {
        if (!state.url) return;
        try {
            const response = await fetch(state.url);
            const blob = await response.blob();
            downloadBlob(blob, `selenode_music_${Date.now()}.wav`);
        } catch (error) {
            showToast(`下载失败：${error.message}`, 'error');
        }
    });
}
