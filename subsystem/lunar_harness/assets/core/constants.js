/**
 * 星月智能 · 桌面端 / 移动端共享常量
 *
 * 这里只放两端语义完全一致的值：接口地址、存储键、固定文案。
 * 带端差异的常量（重连次数、超时、页面尺寸等）留在各端自己的配置里。
 */

/** 浏览器缓存缺失且尚未输入称呼时的兜底用户名 */
export const DEFAULT_USER_NAME = '子幽';

/**
 * 用户身份存储键：称呼与头像缓存都按浏览器保存一份。
 *
 * 桌面布局（/）与移动布局（/mobile/）同源共用 localStorage，切换布局必须仍是同一个人，
 * 因此不再按路径拆分键名；不同浏览器（不同设备 / 不同浏览器）各自一份，互不覆盖。
 */
export const USER_NAME_STORAGE_KEY = 'lunar.user-name';

/** 用户自选头像的本地缓存键（每浏览器一份） */
export const USER_AVATAR_STORAGE_KEY = 'lunar.avatar';

/** 绘制头像的本地缓存前缀（每浏览器一份） */
export const DRAWN_AVATAR_STORAGE_PREFIX = 'lunar.avatar-art.';

/** 后端接口 */
export const ENDPOINTS = {
	/** 发送消息（OpenAI 兼容消息数组） */
	sendMessage: '/write/message',
	/** 写入文件（X-File-Name 头传路径） */
	writeFile: '/file/write',
	/** 按句柄解析资源文件名 */
	resolveResource: '/file/resource/resolve',
	/** 通用配置（角色渲染器；YAML 由后端转换为 JSON） */
	generalConfig: '/config/read/general',
	/** 共享视频平台域名表（webpage 信封声明 web_video 的唯一来源） */
	videoPlatformHosts: '/media/video-platform-hosts'
};
