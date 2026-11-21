// ============================================================
//  星月智能 · 消息终端 — 用户头像（展示 / 自定义）
// ============================================================

/** 初始化左侧导航栏头像：展示当前头像，点击打开选择弹窗 */
function initUserAvatar() {
    const img = document.getElementById('userAvatarImg');
    const btn = document.getElementById('userAvatarBtn');
    if (!img || !btn || !window.LunarShared) return;

    // 群头像堆叠里的“我”、侧栏头像共用同一份自定义头像
    const stackImg = document.getElementById('groupSelfAvatar');

    const refresh = (name) => {
        const label = name || backendUserName || '我';
        window.LunarShared.avatar.applyAvatarImage(img, 'user', label);
        if (stackImg) window.LunarShared.avatar.applyAvatarImage(stackImg, 'user', label);
    };
    refresh();

    btn.addEventListener('click', async () => {
        await window.LunarShared.avatar.openAvatarPicker({ name: backendUserName || '我' });
        refresh();
    });

    window.addEventListener('lunar:avatar-change', () => refresh());
    // 称呼在头像弹窗里改：默认头像首字与配色要跟着换
    window.addEventListener('lunar:user-name-change', event => refresh(event.detail && event.detail.name));
}
