// ===== 文本嵌入：/agent/embeddings =====

import { studio } from './api.js';
import {
    $, copyText, cosineSimilarity, setBusy, showToast, vectorNorm,
} from './shared.js';

const simA = $('#simA');
const simB = $('#simB');
const embedRun = $('#embedRun');
const embedClear = $('#embedClear');
const embedCopy = $('#embedCopy');
const embedMeta = $('#embedMeta');
const embedVector = $('#embedVector');
const embedPlot = $('#embedPlot');
const simScore = $('#simScore');
const simDetail = $('#simDetail');

const state = {
    vector: null,
    model: '',
    busy: false,
};

function cssColor(name, fallback) {
    const value = getComputedStyle(document.body).getPropertyValue(name).trim();
    return value || fallback;
}

function drawPlot(vector) {
    const rect = embedPlot.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    const width = Math.max(320, Math.round(rect.width));
    const height = 150;
    embedPlot.width = Math.round(width * dpr);
    embedPlot.height = Math.round(height * dpr);
    const ctx = embedPlot.getContext('2d');
    if (!ctx) return;

    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, width, height);

    const accent = cssColor('--accent', '#0099ff');
    const border = cssColor('--line', 'rgba(0,0,0,0.1)');
    const muted = cssColor('--t3', 'rgba(120,120,128,1)');
    const margin = 22;

    ctx.strokeStyle = border;
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(0, height / 2);
    ctx.lineTo(width, height / 2);
    ctx.stroke();

    if (!vector.length) return;

    let maxAbs = 0;
    let min = vector[0];
    let max = vector[0];
    for (const value of vector) {
        maxAbs = Math.max(maxAbs, Math.abs(value));
        min = Math.min(min, value);
        max = Math.max(max, value);
    }
    maxAbs = maxAbs || 1;

    ctx.strokeStyle = accent;
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    for (let x = 0; x < width; x += 1) {
        const index = Math.min(vector.length - 1, Math.floor((x / width) * vector.length));
        const y = height / 2 - (vector[index] / maxAbs) * (height / 2 - margin);
        if (x === 0) ctx.moveTo(x, y);
        else ctx.lineTo(x, y);
    }
    ctx.stroke();

    ctx.fillStyle = muted;
    ctx.font = '10px "Cascadia Mono", monospace';
    ctx.fillText(`min ${min.toFixed(4)}`, 6, height - 6);
    ctx.fillText(`max ${max.toFixed(4)}`, 6, 13);
    ctx.fillStyle = accent;
    ctx.fillText(`dim ${vector.length}`, width - 62, 13);
}

function renderVector(data, elapsed) {
    const embedding = data?.data?.[0]?.embedding;
    if (!Array.isArray(embedding) || !embedding.length) {
        throw new Error(`响应中没有 embedding：\n${JSON.stringify(data, null, 2)}`);
    }

    state.vector = embedding;
    state.model = data.model || '';

    const norm = vectorNorm(embedding);
    embedMeta.textContent = [
        state.model,
        `${embedding.length} 维`,
        `L2 = ${norm.toFixed(6)}`,
        `${Math.round(elapsed)} ms`,
    ].filter(Boolean).join(' · ');
    embedVector.textContent = JSON.stringify(embedding, null, 2);
    embedCopy.disabled = false;
    drawPlot(embedding);
}

async function run() {
    if (state.busy) return;
    const textA = simA.value.trim();
    if (!textA) {
        showToast('请填写文本 A', 'error');
        simA.focus();
        return;
    }

    state.busy = true;
    setBusy(embedRun, true, '计算中');
    embedMeta.textContent = '正在计算嵌入…';

    const startedAt = performance.now();
    try {
        const dataA = await studio.embed(textA);
        renderVector(dataA, performance.now() - startedAt);

        const textB = simB.value.trim();
        if (textB) {
            const dataB = await studio.embed(textB);
            const embeddingB = dataB?.data?.[0]?.embedding;
            if (!Array.isArray(embeddingB) || !embeddingB.length) {
                throw new Error(`文本 B 响应中没有 embedding：\n${JSON.stringify(dataB, null, 2)}`);
            }
            const score = cosineSimilarity(state.vector, embeddingB);
            simScore.textContent = score.toFixed(6);
            simDetail.textContent = `A/B 维度 ${state.vector.length} / ${embeddingB.length}；模型 ${dataB.model || state.model || '—'}`;
        } else {
            simScore.textContent = '—';
            simDetail.textContent = '未填写文本 B，只计算了单条嵌入';
        }

        showToast('嵌入计算完成', 'success');
    } catch (error) {
        embedMeta.textContent = '计算失败';
        embedVector.textContent = error.message;
        embedCopy.disabled = true;
        simScore.textContent = '—';
        simDetail.textContent = '计算失败';
        showToast(`计算失败：${error.message}`, 'error');
    } finally {
        state.busy = false;
        setBusy(embedRun, false);
    }
}

function clearAll() {
    state.vector = null;
    state.model = '';
    simA.value = '';
    simB.value = '';
    embedMeta.textContent = '等待计算';
    embedVector.textContent = '向量将以完整数值形式显示在这里。';
    embedCopy.disabled = true;
    simScore.textContent = '—';
    simDetail.textContent = '填写两段文本后计算';
    const ctx = embedPlot.getContext('2d');
    if (ctx) ctx.clearRect(0, 0, embedPlot.width, embedPlot.height);
}

export function initEmbed() {
    embedRun.addEventListener('click', run);
    embedClear.addEventListener('click', clearAll);

    embedCopy.addEventListener('click', async () => {
        if (!state.vector) return;
        try {
            await copyText(JSON.stringify(state.vector, null, 2));
            showToast('已复制向量 JSON', 'success');
        } catch (error) {
            showToast(`复制失败：${error.message}`, 'error');
        }
    });

    window.addEventListener('resize', () => {
        if (state.vector) drawPlot(state.vector);
    });

    clearAll();
}
