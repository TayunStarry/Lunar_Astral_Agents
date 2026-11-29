// ===== 图像面板：/agent/images/generations（文生图 / 图生图） =====

import { studio } from './api.js';
import {
    $, $$, downloadDataUrl, readFileAsDataUrl, setBusy, showToast,
} from './shared.js';

const imageMode = $('#imageMode');
const imagePrompt = $('#imagePrompt');
const imageNegative = $('#imageNegative');
const imageSize = $('#imageSize');
const imageSampler = $('#imageSampler');
const imageSteps = $('#imageSteps');
const imageCfg = $('#imageCfg');
const imageSeed = $('#imageSeed');
const imageCount = $('#imageCount');
const imageStrength = $('#imageStrength');
const imageStrengthField = $('#imageStrengthField');
const imageGenerate = $('#imageGenerate');
const imageResults = $('#imageResults');
const imageResultMeta = $('#imageResultMeta');
const imageHint = $('#imageHint');
const imageInitZone = $('#imageInitZone');
const imageInitInput = $('#imageInitInput');
const imageInitPick = $('#imageInitPick');
const imageInitPreview = $('#imageInitPreview');
const imageInitImage = $('#imageInitImage');
const imageInitMeta = $('#imageInitMeta');
const imageInitClear = $('#imageInitClear');
const imagePresets = $('#imagePresets');
const imageSeedRandom = $('#imageSeedRandom');
const imageParamNote = $('#imageParamNote');

const state = {
    mode: 'text',
    initImage: null,
};

function updateParamNote() {
    if (!imageParamNote) return;
    const sampler = imageSampler.value || 'euler';
    const cfg = imageCfg.value.trim() || '1';
    const steps = imageSteps.value.trim() || '40';
    imageParamNote.textContent = `${sampler} · CFG ${cfg} · ${steps} steps`;
}

function syncPresets() {
    if (!imagePresets) return;
    $$('.preset-chip', imagePresets).forEach((chip) => {
        chip.classList.toggle('active', chip.dataset.size === imageSize.value);
    });
}

function setSeed(value) {
    imageSeed.value = String(value);
}

function setMode(mode) {
    state.mode = mode;
    $$('.mode-btn', imageMode).forEach((button) => {
        button.classList.toggle('active', button.dataset.mode === mode);
    });
    imageInitZone.classList.toggle('hidden', mode !== 'init');
    imageStrengthField.classList.toggle('hidden', mode !== 'init');
    imageHint.textContent = mode === 'init'
        ? '图生图会以底图为基础做潜空间重绘；重绘强度越高，越接近文字描述。'
        : '首次加载图像模型需要预热，生成过程会占用 GPU 槽位。';
}

function setInitImage(image) {
    state.initImage = image;
    if (!image) {
        imageInitPreview.classList.add('hidden');
        imageInitPick.classList.remove('hidden');
        imageInitImage.removeAttribute('src');
        imageInitMeta.textContent = '未选择';
        return;
    }
    imageInitImage.src = image.dataUrl;
    imageInitMeta.textContent = `${image.name} · ${image.mime}`;
    imageInitPick.classList.add('hidden');
    imageInitPreview.classList.remove('hidden');
    setMode('init');
}

async function acceptInitFile(file) {
    if (!file) return;
    if (!file.type.startsWith('image/')) {
        showToast('底图必须是图片文件', 'error');
        return;
    }
    try {
        const dataUrl = await readFileAsDataUrl(file);
        setInitImage({ dataUrl, mime: file.type, name: file.name });
    } catch (error) {
        showToast(error.message, 'error');
    }
}

function showLightbox(dataUrl) {
    const overlay = document.createElement('div');
    overlay.className = 'lightbox';
    const img = document.createElement('img');
    img.src = dataUrl;
    img.alt = '生成结果预览';
    const close = document.createElement('button');
    close.className = 'lightbox-close';
    close.innerHTML = '<i class="fas fa-xmark"></i>';
    const dismiss = () => {
        document.removeEventListener('keydown', onKey);
        overlay.remove();
    };
    const onKey = (event) => {
        if (event.key === 'Escape') dismiss();
    };
    close.addEventListener('click', dismiss);
    overlay.addEventListener('click', (event) => {
        if (event.target === overlay) dismiss();
    });
    document.addEventListener('keydown', onKey);
    overlay.append(close, img);
    document.body.append(overlay);
}

function renderResults(items, meta) {
    imageResults.innerHTML = '';
    if (!items.length) {
        imageResults.innerHTML = `
            <div class="empty-state small">
                <i class="fas fa-image"></i>
                <p>结果将在这里展示</p>
            </div>`;
        return;
    }

    items.forEach((item, index) => {
        const card = document.createElement('div');
        card.className = 'image-card';

        const img = document.createElement('img');
        img.src = item.dataUrl;
        img.alt = `生成结果 ${index + 1}`;
        img.addEventListener('click', () => showLightbox(item.dataUrl));
        card.append(img);

        const actions = document.createElement('div');
        actions.className = 'image-card-actions';

        const download = document.createElement('button');
        download.className = 'btn-glass';
        download.innerHTML = '<i class="fas fa-download"></i><span>下载</span>';
        download.addEventListener('click', () => {
            downloadDataUrl(item.dataUrl, `selenode_${Date.now()}_${index + 1}.png`);
        });

        const useAsInit = document.createElement('button');
        useAsInit.className = 'btn-glass';
        useAsInit.innerHTML = '<i class="fas fa-paintbrush"></i><span>用作底图</span>';
        useAsInit.addEventListener('click', () => {
            setInitImage({ dataUrl: item.dataUrl, mime: 'image/png', name: `结果 ${index + 1}` });
            showToast('已设为图生图底图', 'success');
        });

        actions.append(download, useAsInit);
        card.append(actions);
        imageResults.append(card);
    });

    if (meta) {
        imageResultMeta.textContent = meta;
    }
}

async function generate() {
    const prompt = imagePrompt.value.trim();
    if (!prompt) {
        showToast('请填写提示词', 'error');
        imagePrompt.focus();
        return;
    }
    if (state.mode === 'init' && !state.initImage) {
        showToast('图生图需要先选择底图', 'error');
        return;
    }

    const [width, height] = imageSize.value.split('x').map((value) => Number(value));
    const body = {
        prompt,
        negative_prompt: imageNegative.value.trim(),
        width,
        height,
        steps: Number(imageSteps.value) || undefined,
        cfg_scale: Number(imageCfg.value) || undefined,
        n: Number(imageCount.value) || 1,
        sampler: imageSampler.value || undefined,
    };

    const seedValue = imageSeed.value.trim();
    if (seedValue) body.seed = Number(seedValue);
    if (state.mode === 'init' && state.initImage) {
        body.init_image = state.initImage.dataUrl.split(',')[1] || state.initImage.dataUrl;
        body.strength = Number(imageStrength.value) || 0.6;
    }

    setBusy(imageGenerate, true, '生成中');
    imageResults.innerHTML = `
        <div class="empty-state small">
            <span class="spinner"></span>
            <p>图像模型推理中…</p>
            <span>首次运行需要加载模型，请耐心等待。</span>
        </div>`;
    imageResultMeta.textContent = '生成中…';

    const startedAt = performance.now();
    try {
        const data = await studio.images.generate(body);
        const images = Array.isArray(data?.data) ? data.data : [];
        const items = images
            .map((entry) => entry?.b64_json)
            .filter(Boolean)
            .map((b64) => ({ dataUrl: `data:image/png;base64,${b64}` }));

        if (!items.length) {
            throw new Error(`响应中没有图像数据：\n${JSON.stringify(data, null, 2)}`);
        }

        const elapsed = performance.now() - startedAt;
        renderResults(items, `${items.length} 张 · ${width} × ${height} · ${Math.round(elapsed)} ms`);
        showToast(`生成完成，共 ${items.length} 张`, 'success');
    } catch (error) {
        imageResults.innerHTML = '';
        const card = document.createElement('div');
        card.className = 'error-card';
        card.textContent = error.message;
        imageResults.append(card);
        imageResultMeta.textContent = '生成失败';
        showToast(`生成失败：${error.message}`, 'error');
    } finally {
        setBusy(imageGenerate, false);
    }
}

export function initImage() {
    $$('.mode-btn', imageMode).forEach((button) => {
        button.addEventListener('click', () => setMode(button.dataset.mode));
    });

    imageGenerate.addEventListener('click', generate);

    if (imagePresets) {
        imagePresets.addEventListener('click', (event) => {
            const chip = event.target.closest('.preset-chip');
            if (!chip) return;
            imageSize.value = chip.dataset.size;
            syncPresets();
        });
    }

    imageSize.addEventListener('change', syncPresets);

    if (imageSeedRandom) {
        imageSeedRandom.addEventListener('click', () => {
            setSeed(Math.floor(Math.random() * 2147483647));
        });
    }

    [imageSampler, imageSteps, imageCfg].forEach((input) => {
        input.addEventListener('input', updateParamNote);
        input.addEventListener('change', updateParamNote);
    });

    imageInitPick.addEventListener('click', () => imageInitInput.click());
    imageInitInput.addEventListener('change', () => {
        acceptInitFile(imageInitInput.files[0]);
        imageInitInput.value = '';
    });
    imageInitClear.addEventListener('click', () => setInitImage(null));

    ['dragover', 'dragleave', 'drop'].forEach((eventName) => {
        imageInitPick.addEventListener(eventName, (event) => {
            event.preventDefault();
            imageInitPick.classList.toggle('dragover', eventName === 'dragover');
            if (eventName === 'drop') {
                acceptInitFile(event.dataTransfer.files[0]);
            }
        });
    });

    setMode('text');
    syncPresets();
    updateParamNote();
}
