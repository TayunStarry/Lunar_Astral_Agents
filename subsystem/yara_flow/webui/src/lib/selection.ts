// 页面文本选区工具
// 自动刷新会替换列表数据、重建 DOM 节点或强制滚动，导致用户正在拖选/已选中的文本被清掉。
// 刷新前用这个函数判断当前是否还有选区，有就跳过本次刷新，等用户取消选区后再恢复。

export function hasActiveTextSelection(): boolean {
  const selection = window.getSelection()
  if (selection && selection.rangeCount > 0 && !selection.isCollapsed && selection.toString().length > 0) {
    return true
  }
  // 输入框里的拖选也算，避免刷新时把输入框的选区打断
  const active = document.activeElement
  if (active instanceof HTMLInputElement || active instanceof HTMLTextAreaElement) {
    try {
      return active.selectionStart !== null && active.selectionEnd !== null && active.selectionStart !== active.selectionEnd
    } catch {
      return false
    }
  }
  return false
}
