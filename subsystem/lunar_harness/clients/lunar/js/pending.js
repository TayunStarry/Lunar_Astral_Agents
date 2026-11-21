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

function setupDragEvents() {
    document.addEventListener('dragenter', (e) => {
        e.preventDefault();
        dragCounter++;
        if (dragCounter === 1 && e.dataTransfer && Array.from(e.dataTransfer.types).includes('Files')) {
            dragOverlay.classList.add('active');
        }
    });
    document.addEventListener('dragover', (e) => e.preventDefault());
    document.addEventListener('dragleave', (e) => {
        e.preventDefault();
        dragCounter--;
        if (dragCounter === 0) dragOverlay.classList.remove('active');
    });
    document.addEventListener('drop', (e) => {
        e.preventDefault();
        dragCounter = 0;
        dragOverlay.classList.remove('active');
        const files = e.dataTransfer && e.dataTransfer.files;
        if (files && files.length) addPendingFiles(Array.from(files));
    });
}
