// ============================================================
//  星月智能 · 消息终端 — 群聊 @ 提及
// ============================================================

/** 给输入框挂上 @ 成员候选菜单（月华 / 琉璃） */
function initMentions() {
    if (!window.LunarShared || !window.LunarShared.mentions) return;
    const input = document.getElementById('messageInput');
    const menu = document.getElementById('mentionMenu');
    window.LunarShared.mentions.attachMentionMenu(input, menu);
}
