/**
 * 移动端用户称呼：读写逻辑来自共享层，称呼编辑入口在头像弹窗内。
 */
import { UserName } from '/assets/core/username.js';

const userName = new UserName();

/** 启动时确保称呼可用（未设置时回落到默认称呼） */
export function initUserName() {
	return userName.init();
}

/** 构造发送给月华的用户名前缀 */
export function getUserNamePrefix() {
	return userName.prefix();
}

/** 当前用户称呼（用于群聊头像与消息归属） */
export function getUserName() {
	return userName.name || '我';
}
