/**
 * 星月智能 · 记忆库 — 图片与字符计数小工具
 */

export const CONTENT_LIMIT = 512;

const IMAGE_MIME_BY_EXT = {
    jpg: 'image/jpeg',
    jpeg: 'image/jpeg',
    png: 'image/png',
    gif: 'image/gif',
    webp: 'image/webp',
    bmp: 'image/bmp',
    svg: 'image/svg+xml',
    avif: 'image/avif',
    ico: 'image/x-icon',
    tif: 'image/tiff',
    tiff: 'image/tiff',
    heic: 'image/heic',
    heif: 'image/heif',
};

/** 按 Unicode 码点计数，与后端 len([]rune(text)) 保持一致 */
export function countRunes(text) {
    return Array.from(String(text || '')).length;
}

/** 取小写扩展名（不含点） */
export function extensionOf(name) {
    const value = String(name || '');
    const index = value.lastIndexOf('.');
    return index >= 0 ? value.slice(index + 1).toLowerCase() : '';
}

/** 取图片 MIME：优先浏览器声明，其次扩展名 */
export function mimeOf(file) {
    if (file?.type) return file.type;
    return IMAGE_MIME_BY_EXT[extensionOf(file?.name)] || 'image/png';
}

/** 是否为图片文件 */
export function isImageFile(file) {
    if (!file) return false;
    if (String(file.type || '').startsWith('image/')) return true;
    return Boolean(IMAGE_MIME_BY_EXT[extensionOf(file.name)]);
}

/** 从图片地址推断 MIME */
export function mimeFromUrl(url) {
    return IMAGE_MIME_BY_EXT[extensionOf(url)] || 'image/png';
}
