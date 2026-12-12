/**
 * 琉璃桌面 · 启动装配
 *
 * 只做两件事，都不属于桌面业务逻辑：
 *  1. 套用共享壁纸（/assets/core/background.js），让「设置 - 外观」里选的底图
 *     在琉璃桌面同样生效，而不是这张页面自己硬编码一张图。
 *  2. 深浅色切换：默认跟随系统，手动切换后记住选择。
 */

import { applyBackground } from '/assets/core/background.js';

const THEME_KEY = 'crystal.theme';
const root = document.documentElement;
const body = document.body;
const toggleBtn = document.getElementById('themeToggle');
const toggleIcon = toggleBtn ? toggleBtn.querySelector('i') : null;

function readSavedTheme() {
    try {
        const saved = localStorage.getItem(THEME_KEY);
        return saved === 'dark' || saved === 'light' ? saved : null;
    } catch (err) {
        return null;
    }
}

function systemTheme() {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function renderTheme(theme) {
    const dark = theme === 'dark';
    body.classList.toggle('dark-mode', dark);
    root.dataset.theme = theme;
    if (toggleIcon) {
        toggleIcon.classList.toggle('fa-moon', !dark);
        toggleIcon.classList.toggle('fa-sun', dark);
    }
    if (toggleBtn) {
        toggleBtn.setAttribute('aria-pressed', String(dark));
        toggleBtn.title = dark ? '切换到浅色' : '切换到深色';
    }
}

const savedTheme = readSavedTheme();
renderTheme(savedTheme || systemTheme());

if (toggleBtn) {
    toggleBtn.addEventListener('click', () => {
        const next = body.classList.contains('dark-mode') ? 'light' : 'dark';
        renderTheme(next);
        try {
            localStorage.setItem(THEME_KEY, next);
        } catch (err) {
            /* 隐私模式下写不进去，本次会话仍按已切换的主题渲染 */
        }
    });
}

// 用户没有手动指定过时，跟随系统设置变化
const media = window.matchMedia('(prefers-color-scheme: dark)');
const onSystemThemeChange = () => {
    if (!readSavedTheme()) {
        renderTheme(systemTheme());
    }
};
if (typeof media.addEventListener === 'function') {
    media.addEventListener('change', onSystemThemeChange);
}

applyBackground(document);
