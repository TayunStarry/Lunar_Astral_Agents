// ===== 通用 DOM 与格式化工具 =====
// 约定：不截断任何承载信息的文本，所有展示交给容器的滚动与换行。

export const $ = (selector, root = document) => root.querySelector(selector);
export const $$ = (selector, root = document) => Array.from(root.querySelectorAll(selector));

export function escapeHtml(value) {
    return String(value)
        .replaceAll('&', '&amp;')
        .replaceAll('<', '&lt;')
        .replaceAll('>', '&gt;')
        .replaceAll('"', '&quot;')
        .replaceAll("'", '&#39;');
}

export function formatBytes(bytes) {
    if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    const index = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
    const value = bytes / 1024 ** index;
    return `${value.toFixed(index === 0 ? 0 : 1)} ${units[index]}`;
}

export function formatMs(ms) {
    if (!Number.isFinite(ms)) return '—';
    if (ms < 1000) return `${Math.round(ms)} ms`;
    return `${(ms / 1000).toFixed(2)} s`;
}

export function formatClock(value = Date.now()) {
    return new Date(value).toLocaleTimeString('zh-CN', { hour12: false });
}

export function formatShortTime(value) {
    if (!value) return '—';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return String(value);
    const pad = (n) => String(n).padStart(2, '0');
    return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function parseJsonObject(text, label = 'JSON') {
    const trimmed = String(text ?? '').trim();
    if (!trimmed) return {};
    let parsed;
    try {
        parsed = JSON.parse(trimmed);
    } catch (error) {
        throw new Error(`${label} 不是有效 JSON：${error.message}`);
    }
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error(`${label} 必须是 JSON 对象`);
    }
    return parsed;
}

// ===== Toast =====
let toastTimer = null;

export function showToast(message, type = 'info') {
    const toast = $('#toast');
    if (!toast) return;
    toast.textContent = String(message);
    toast.className = `toast visible ${type}`;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
        toast.classList.remove('visible');
    }, 3200);
}

// ===== 按钮忙碌态 =====
export function setBusy(button, busy, busyText = '处理中…') {
    if (!button) return;
    if (busy) {
        button.dataset.idleHtml = button.innerHTML;
        button.disabled = true;
        button.innerHTML = `<span class="spinner"></span><span>${escapeHtml(busyText)}</span>`;
        return;
    }
    button.disabled = false;
    if (button.dataset.idleHtml) {
        button.innerHTML = button.dataset.idleHtml;
        delete button.dataset.idleHtml;
    }
}

// ===== 文件读取 =====
export function readFileAsDataUrl(file) {
    return new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result || ''));
        reader.onerror = () => reject(new Error(`读取文件失败：${file.name}`));
        reader.readAsDataURL(file);
    });
}

export function dataUrlToBase64(dataUrl) {
    const raw = String(dataUrl || '');
    const comma = raw.indexOf(',');
    return comma >= 0 ? raw.slice(comma + 1) : raw;
}

export function base64ToBlob(base64, mime = 'application/octet-stream') {
    const binary = atob(String(base64 || ''));
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) {
        bytes[i] = binary.charCodeAt(i);
    }
    return new Blob([bytes], { type: mime });
}

export function downloadBlob(blob, filename) {
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = filename;
    link.click();
    URL.revokeObjectURL(url);
}

export function downloadBase64(base64, mime, filename) {
    downloadBlob(base64ToBlob(base64, mime), filename);
}

export function downloadDataUrl(dataUrl, filename) {
    const link = document.createElement('a');
    link.href = dataUrl;
    link.download = filename;
    link.click();
}

export async function copyText(text) {
    await navigator.clipboard.writeText(String(text ?? ''));
}

// ===== 数学与展示 =====
export function cosineSimilarity(a, b) {
    const length = Math.min(a.length, b.length);
    let dot = 0;
    let normA = 0;
    let normB = 0;
    for (let i = 0; i < length; i += 1) {
        dot += a[i] * b[i];
        normA += a[i] * a[i];
        normB += b[i] * b[i];
    }
    if (normA === 0 || normB === 0) return 0;
    return dot / (Math.sqrt(normA) * Math.sqrt(normB));
}

export function vectorNorm(vector) {
    let sum = 0;
    for (const value of vector) sum += value * value;
    return Math.sqrt(sum);
}

export function renderEmpty(container, icon, title, hint = '') {
    container.innerHTML = '';
    const wrapper = document.createElement('div');
    wrapper.className = 'empty-state small';
    const iconEl = document.createElement('i');
    iconEl.className = `fas ${icon}`;
    wrapper.append(iconEl);
    const titleEl = document.createElement('p');
    titleEl.textContent = title;
    wrapper.append(titleEl);
    if (hint) {
        const hintEl = document.createElement('span');
        hintEl.textContent = hint;
        wrapper.append(hintEl);
    }
    container.append(wrapper);
}

export function imageFromDataUrl(dataUrl) {
    const img = document.createElement('img');
    img.src = dataUrl;
    img.alt = '生成结果';
    return img;
}
