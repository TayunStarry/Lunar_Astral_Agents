// ============================================================
//  星月智能 · 消息终端 — 文件拖放 / 待发送附件（悬浮气泡）
// ============================================================

// ---------- 文件拖放 / 待发送附件（共享浮动气泡） ----------
// 预览对象、气泡 DOM 与视频抽帧统一由 assets/core/pending-files.js 提供，
// 与移动端共用同一份实现；这里只维护桌面端的待发送列表与容器显隐。

function pendingFilesApi() {
    return window.LunarShared.pendingFiles;
}

async function addPendingFiles(files) {
    const { createFilePreview } = pendingFilesApi();
    files.forEach(file => pendingFiles.push(createFilePreview(file)));
    renderPendingAttachments();
}

function renderPendingAttachments() {
    const { renderPendingFileBubbles } = pendingFilesApi();
    pendingAttachments.hidden = !pendingFiles.length;
    renderPendingFileBubbles(pendingAttachments, pendingFiles, { onRemove: removePendingFile });
}

function removePendingFile(entry) {
    const index = pendingFiles.indexOf(entry);
    if (index < 0) return;
    pendingFiles.splice(index, 1);
    pendingFilesApi().revokeFilePreview(entry);
    renderPendingAttachments();
}

function clearPendingFiles() {
    pendingFilesApi().revokeAllFilePreviews(pendingFiles);
    pendingFiles = [];
    renderPendingAttachments();
}

/** 是否为携带文件的拖拽（普通文本拖拽不显示上传遮罩）。 */
function hasFileDrag(event) {
    const types = event.dataTransfer && event.dataTransfer.types;
    return !!types && Array.from(types).includes('Files');
}

function setupDragEvents() {
    const showOverlay = () => {
        dragOverlay.classList.add('visible');
        dragOverlay.setAttribute('aria-hidden', 'false');
    };
    const hideOverlay = () => {
        dragCounter = 0;
        dragOverlay.classList.remove('visible');
        dragOverlay.setAttribute('aria-hidden', 'true');
    };

    document.addEventListener('dragenter', (e) => {
        if (!hasFileDrag(e)) return;
        e.preventDefault();
        dragCounter++;
        showOverlay();
    });
    // 始终阻止浏览器默认打开文件；仅文件拖拽显示遮罩
    document.addEventListener('dragover', (e) => {
        e.preventDefault();
        if (!hasFileDrag(e)) return;
        if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
        showOverlay();
    });
    document.addEventListener('dragleave', (e) => {
        e.preventDefault();
        dragCounter = Math.max(0, dragCounter - 1);
        if (dragCounter === 0) hideOverlay();
    });
    document.addEventListener('drop', (e) => {
        e.preventDefault();
        hideOverlay();
        const files = e.dataTransfer && e.dataTransfer.files;
        if (files && files.length) addPendingFiles(Array.from(files));
    });
}
