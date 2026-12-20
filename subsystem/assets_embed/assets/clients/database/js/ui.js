/**
 * 星月智能 · 数据库 — 轻提示 / 弹窗 / 分页 / 主题与通用格式化
 */

const TOAST_LIFE_MS = 2800;
const TOAST_MAX_VISIBLE = 3;

/** HTML 转义 */
export function escapeHtml(value) {
    return String(value == null ? '' : value)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

/** Unix 秒 → 本地时间 */
export function formatTime(timestamp) {
    const value = Number(timestamp);
    if (!Number.isFinite(value) || value <= 0) return '—';
    const date = new Date(value * 1000);
    const pad = (number) => String(number).padStart(2, '0');
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/** 字节数 → 可读文本 */
export function formatBytes(bytes) {
    const value = Number(bytes);
    if (!Number.isFinite(value) || value <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let size = value;
    let index = 0;
    while (size >= 1024 && index < units.length - 1) {
        size /= 1024;
        index += 1;
    }
    return `${size.toFixed(index === 0 ? 0 : 1)} ${units[index]}`;
}

/** 单元格展示值 */
export function displayValue(value) {
    if (value === null || value === undefined) return 'NULL';
    if (typeof value === 'object') return JSON.stringify(value);
    return String(value);
}

/** 轻提示 */
export function toast(message, type = '') {
    const container = document.getElementById('toast-root');
    const text = String(message == null ? '' : message).trim();
    if (!container || !text) return;
    const last = container.lastElementChild;
    if (last && last.dataset.text === text && last.dataset.type === type) {
        last.classList.add('visible');
        restartToastTimer(last);
        return;
    }
    const element = document.createElement('div');
    element.className = `toast${type ? ` ${type}` : ''}`;
    element.dataset.text = text;
    element.dataset.type = type;
    element.textContent = text;
    container.append(element);
    while (container.childElementCount > TOAST_MAX_VISIBLE) {
        container.firstElementChild.remove();
    }
    requestAnimationFrame(() => element.classList.add('visible'));
    restartToastTimer(element);
}

function restartToastTimer(element) {
    if (element.toastTimer) clearTimeout(element.toastTimer);
    element.toastTimer = setTimeout(() => {
        element.classList.remove('visible');
        setTimeout(() => element.remove(), 220);
    }, TOAST_LIFE_MS);
}

/** 按钮忙碌态 */
export function setButtonBusy(button, busy, busyText = '处理中…') {
    if (!button) return;
    if (busy) {
        if (!button.dataset.originalHtml) button.dataset.originalHtml = button.innerHTML;
        button.disabled = true;
        button.innerHTML = `<span class="spinner"></span><span>${escapeHtml(busyText)}</span>`;
        return;
    }
    button.disabled = false;
    if (button.dataset.originalHtml) {
        button.innerHTML = button.dataset.originalHtml;
        delete button.dataset.originalHtml;
    }
}

/** 分页条：上一页 / 页码 / 下一页 */
export function renderPager(container, page, pageCount) {
    if (!container) return;
    container.innerHTML = `
        <span class="pager-info">第 ${page} / ${pageCount} 页</span>
        <div class="pager-actions">
            <button class="qq-iconbtn" type="button" data-page-action="prev"
                title="上一页" aria-label="上一页" ${page <= 1 ? 'disabled' : ''}>
                <i class="fas fa-chevron-left"></i>
            </button>
            <button class="qq-iconbtn" type="button" data-page-action="next"
                title="下一页" aria-label="下一页" ${page >= pageCount ? 'disabled' : ''}>
                <i class="fas fa-chevron-right"></i>
            </button>
        </div>
    `;
}

// ===== 弹窗（骨架复用 qqnt.css 的 .qq-modal-*） =====
const modalStack = [];

/**
 * @param {{title:string, body?:string|Node, footer?:string|Node, narrow?:boolean, wide?:boolean, onClose?:Function}} options
 */
export function openModal({ title, body = '', footer = '', narrow = false, wide = false, onClose } = {}) {
    const root = document.getElementById('modal-root');
    const mask = document.createElement('div');
    mask.className = 'qq-modal-mask';

    const modal = document.createElement('section');
    modal.className = `qq-modal${narrow ? ' narrow' : ''}${wide ? ' wide' : ''}`;
    modal.setAttribute('role', 'dialog');
    modal.setAttribute('aria-modal', 'true');
    modal.innerHTML = `
        <header class="qq-modal-head">
            <h2></h2>
            <button class="qq-iconbtn" type="button" data-modal-close title="关闭" aria-label="关闭">
                <i class="fas fa-xmark"></i>
            </button>
        </header>
        <div class="qq-modal-body qq-scroll"></div>
        <footer class="qq-modal-foot"></footer>
    `;
    modal.querySelector('h2').textContent = String(title || '');
    const bodyEl = modal.querySelector('.qq-modal-body');
    const footerEl = modal.querySelector('.qq-modal-foot');
    mountContent(bodyEl, body);
    mountContent(footerEl, footer);
    if (!footerEl.childElementCount) footerEl.classList.add('hidden');

    mask.append(modal);
    root.append(mask);
    requestAnimationFrame(() => mask.classList.add('visible'));

    let closed = false;
    const close = () => {
        if (closed) return;
        closed = true;
        const index = modalStack.indexOf(close);
        if (index >= 0) modalStack.splice(index, 1);
        mask.remove();
        if (typeof onClose === 'function') onClose();
    };
    modalStack.push(close);
    mask.addEventListener('click', (event) => {
        if (event.target === mask) close();
    });
    modal.querySelector('[data-modal-close]').addEventListener('click', close);
    requestAnimationFrame(() => {
        modal.querySelector('.qq-modal-body input, .qq-modal-body textarea, .qq-modal-foot .qq-btn.primary, .qq-modal-foot .qq-btn')?.focus();
    });
    return { close, modal, bodyEl, footerEl };
}

function mountContent(container, content) {
    if (!content) return;
    if (typeof content === 'string') {
        container.innerHTML = content;
        return;
    }
    container.append(content);
}

document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && modalStack.length > 0) {
        event.preventDefault();
        modalStack[modalStack.length - 1]();
    }
});

/** 二次确认 */
export function confirmDialog({ title, message, confirmText = '确认', cancelText = '取消', danger = true }) {
    return new Promise((resolve) => {
        let settled = false;
        const finish = (value) => {
            if (settled) return;
            settled = true;
            resolve(value);
        };
        const handle = openModal({
            title,
            narrow: true,
            body: `<p class="modal-message">${escapeHtml(message)}</p>`,
            footer: `
                <button class="qq-btn" type="button" data-confirm-cancel>${escapeHtml(cancelText)}</button>
                <button class="qq-btn ${danger ? 'danger' : 'primary'}" type="button" data-confirm-ok>${escapeHtml(confirmText)}</button>
            `,
            onClose: () => finish(false),
        });
        handle.footerEl.querySelector('[data-confirm-cancel]').addEventListener('click', () => {
            finish(false);
            handle.close();
        });
        handle.footerEl.querySelector('[data-confirm-ok]').addEventListener('click', () => {
            finish(true);
            handle.close();
        });
    });
}

/** 带 SQL 预览的写操作确认 */
export function confirmSQL(sqlText, confirmText = '执行写操作') {
    return new Promise((resolve) => {
        let settled = false;
        const finish = (value) => {
            if (settled) return;
            settled = true;
            resolve(value);
        };
        const handle = openModal({
            title: '确认执行写操作',
            body: `
                <p class="modal-message">该语句会直接修改数据库文件，执行前请确认内容无误。</p>
                <pre class="sql-preview">${escapeHtml(sqlText)}</pre>
                <div class="sql-warning">只允许行级 INSERT / UPDATE / DELETE；DDL 与多语句会被后端拒绝。</div>
            `,
            footer: `
                <button class="qq-btn" type="button" data-confirm-cancel>取消</button>
                <button class="qq-btn danger" type="button" data-confirm-ok>${escapeHtml(confirmText)}</button>
            `,
            onClose: () => finish(false),
        });
        handle.footerEl.querySelector('[data-confirm-cancel]').addEventListener('click', () => {
            finish(false);
            handle.close();
        });
        handle.footerEl.querySelector('[data-confirm-ok]').addEventListener('click', () => {
            finish(true);
            handle.close();
        });
    });
}

// ===== 主题 =====
const THEME_KEY = 'database.theme';

export function applyTheme() {
    const dark = localStorage.getItem(THEME_KEY) === 'dark';
    document.body.classList.toggle('dark-mode', dark);
    updateThemeButton(dark);
}

export function toggleTheme() {
    const dark = !document.body.classList.contains('dark-mode');
    document.body.classList.toggle('dark-mode', dark);
    localStorage.setItem(THEME_KEY, dark ? 'dark' : 'light');
    updateThemeButton(dark);
}

function updateThemeButton(dark) {
    const button = document.getElementById('theme-btn');
    if (!button) return;
    button.title = dark ? '切换浅色模式' : '切换深色模式';
    button.innerHTML = dark ? '<i class="fas fa-sun"></i>' : '<i class="fas fa-circle-half-stroke"></i>';
}