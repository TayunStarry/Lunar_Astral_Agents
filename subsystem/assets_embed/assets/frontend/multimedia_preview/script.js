/**
 * 图片预览组件，支持缩放、拖拽、键盘控制等功能
 * @class ImagePreview
 */
class MultimediaPreview {
	/** 创建图片预览实例 */
	constructor() {
		/**
		 * 模态框元素
		 * @type {HTMLDivElement|null}
		 */
		this.modal = null;
		/**
		 * 图片元素
		 * @type {HTMLImageElement|null}
		 */
		this.img = null;
		/**
		 * 视频元素
		 * @type {HTMLVideoElement|null}
		 */
		this.video = null;
		/**
		 * 音频元素
		 * @type {HTMLAudioElement|null}
		 */
		this.audio = null;
		/**
		 * 音频容器元素
		 * @type {HTMLDivElement|null}
		 */
		this.audioWrap = null;
		/**
		 * 波形图画布元素
		 * @type {HTMLCanvasElement|null}
		 */
		this.waveformCanvas = null;
		/**
		 * 波形图峰值数据（柱状 min/max）
		 * @type {Array<{min: number, max: number}>|null}
		 */
		this.waveformPeaks = null;
		/**
		 * 波形图绘制循环 ID
		 * @type {number}
		 */
		this.waveformLoop = 0;
		/**
		 * 图片容器元素
		 * @type {HTMLDivElement|null}
		 */
		this.imgContainer = null;
		/**
		 * 缩放信息显示元素
		 * @type {HTMLElement|null}
		 */
		this.zoomInfo = null;
		/**
		 * 当前媒体类型：'image' 或 'video'
		 * @type {'image'|'video'}
		 */
		this.mediaType = 'image';
		/**
		 * 当前图片X偏移量
		 * @type {number}
		 */
		this.currentX = 0;
		/**
		 * 当前图片Y偏移量
		 * @type {number}
		 */
		this.currentY = 0;
		/**
		 * 当前缩放比例
		 * @type {number}
		 */
		this.currentScale = 1;
		/**
		 * 当前按下的指针（鼠标或手指），pointerId → 坐标
		 * @type {Map<number, {x: number, y: number}>}
		 */
		this.pointers = new Map();
		/**
		 * 当前手势状态：drag / pinch
		 * @type {object|null}
		 */
		this.gesture = null;
		/**
		 * 上一次单击的时间与位置（双击缩放判定）
		 * @type {number}
		 */
		this.lastTap = 0;
		this.lastTapX = 0;
		this.lastTapY = 0;
		/**
		 * 当前输入模式：'mouse'（鼠标/触控板/触控笔）或 'touch'（手指）
		 * 由 pointerType 自动判定：触控才启用下滑关闭与双指缩放，鼠标始终是拖拽平移
		 * @type {'mouse'|'touch'}
		 */
		this.inputMode = 'mouse';
		/**
		 * 绑定到 window 的拖拽移动 / 抬起处理函数（松手与关闭时移除）
		 * @type {function(PointerEvent): void}
		 */
		this.boundPointerMove = e => this.onPointerMove(e);
		this.boundPointerUp = e => this.onPointerUp(e);
		/**
		 * 阻止图片被浏览器原生拖拽（否则鼠标拖动会中途触发 dragstart 被取消）
		 * @type {function(DragEvent): void}
		 */
		this.boundDragStart = e => e.preventDefault();
		/**
		 * 滚轮 / 触控板缩放
		 * @type {function(WheelEvent): void}
		 */
		this.boundWheel = e => this.onWheel(e);
		/**
		 * 键盘按键事件处理函数
		 * @type {function(KeyboardEvent): void}
		 */
		this.handleKeyDown = this.handleKeyDown.bind(this);
		/**
		 * 模板HTML内容
		 * @type {string}
		 */
		this.templateHTML = '';
		// 初始化组件
		this.initTemplateHTML();
	}
	/**
	 * 初始化组件，加载模板HTML
	 * @async
	 * @returns {Promise<void>}
	 */
	async initTemplateHTML() {
		this.templateHTML = await fetch('/assets/multimedia_preview/index.html').then(res => res.text());
	}
	/**
	 * 检测文件类型
	 * @param {string} path - 文件路径
	 * @returns {string} - 返回 'image', 'video' 或 'audio'
	 */
	detectMediaType(path) {
		/** 视频文件扩展名列表 */
		const videoExtensions = ['.mp4', '.webm', '.ogg', '.mov', '.avi', '.mkv', '.flv', '.wmv', '.m4v'];
		/** 音频文件扩展名列表 */
		const audioExtensions = ['.mp3', '.wav', '.ogg', '.flac', '.aac', '.m4a', '.wma'];
		/** 文件扩展名 */
		const extension = path.toLowerCase().substring(path.lastIndexOf('.'));
		// 检查文件扩展名是否在视频扩展名列表中
		if (videoExtensions.includes(extension)) return 'video';
		// 检查文件扩展名是否在音频扩展名列表中
		if (audioExtensions.includes(extension)) return 'audio';
		// 默认返回图片类型
		return 'image';
	}
	/**
	 * 预览媒体文件
	 * @async
	 * @param {string} path - 文件路径
	 * @param {string} fileName - 文件名
	 * @param {'image'|'video'|'audio'|''} [forceType] - 强制媒体类型（blob 地址没有扩展名时使用）
	 * @returns {Promise<void>}
	 */
	async preview(path, fileName, forceType = '') {
		// 如果模板未加载，先加载模板
		if (!this.templateHTML) await this.initTemplateHTML();
		// 同一时间只保留一个预览：新预览直接替换旧预览。
		// 若直接新建，this.modal 会指向新遮罩，旧遮罩失去引用后无法关闭，
		// 表现为同时叠着两层预览、只能关掉其中一层。
		this.close();
		// 检测媒体类型
		this.mediaType = forceType || this.detectMediaType(path);
		/** 置换模板中的变量 */
		const html = this.templateHTML
			.replace(/{{path}}/g, path)
			.replace(/{{fileName}}/g, fileName)
			.replace(/{{scale}}/g, '1')
			.replace(/{{x}}/g, '0')
			.replace(/{{y}}/g, '0')
			.replace(/{{scalePercent}}/g, '100')
			.replace(/{{filePath}}/g, path.replace(/^generated[/]/, ''))
			.replace(/{{default-image}}/g, `/favicon.ico`);
		// 创建模态框
		this.modal = document.createElement('div');
		this.modal.innerHTML = html;
		this.modal = this.modal.firstElementChild;
		// 加载媒体文件
		document.body.appendChild(this.modal);
		// 获取元素引用
		this.img = this.modal.querySelector('.image-preview');
		this.video = this.modal.querySelector('.video-preview');
		this.audio = this.modal.querySelector('.audio-preview');
		this.audioWrap = this.modal.querySelector('.audio-preview-wrap');
		this.waveformCanvas = this.modal.querySelector('.audio-waveform');
		this.imgContainer = this.modal.querySelector('.image-drag-container');
		this.zoomInfo = this.modal.querySelector('.zoom-info');
		// 初始化状态
		this.currentScale = 1;
		this.currentX = 0;
		this.currentY = 0;
		this.pointers.clear();
		this.gesture = null;
		this.lastTap = 0;
		this.inputMode = window.matchMedia?.('(pointer: coarse)').matches ? 'touch' : 'mouse';
		// 禁用图片原生拖拽与文本选择，保证鼠标拖动全过程由预览器接管
		if (this.img) this.img.draggable = false;
		/** 视频模式隐藏缩放控制 */
		const zoomGroup = this.modal.querySelector('.control-group');
		/** 视频模式隐藏重置按钮 */
		const resetBtn = this.modal.querySelector('.reset-button');
		/** 视频模式隐藏缩放控制分隔线 */
		const zoomDivider = this.modal.querySelectorAll('.control-divider')[0];
		/** 视频模式隐藏重置按钮分隔线 */
		const resetDivider = this.modal.querySelectorAll('.control-divider')[1];
		// 根据媒体类型设置显示
		if (this.mediaType === 'video') {
			// 显示视频，隐藏图片与音频容器
			this.img.style.display = 'none';
			this.video.style.display = 'block';
			if (this.audioWrap) this.audioWrap.style.display = 'none';
			this.video.src = path;
			this.video.load();
			// 视频模式不需要拖拽容器
			if (this.imgContainer) this.imgContainer.style.display = 'none';
			// 视频模式隐藏缩放控制
			if (zoomGroup) zoomGroup.style.display = 'none';
			if (resetBtn) resetBtn.style.display = 'none';
			if (zoomDivider) zoomDivider.style.display = 'none';
			if (resetDivider) resetDivider.style.display = 'none';
		}
		else if (this.mediaType === 'audio') {
			// 显示音频（波形图 + 控制条），隐藏图片与视频
			this.img.style.display = 'none';
			this.video.style.display = 'none';
			if (this.audioWrap) this.audioWrap.style.display = 'flex';
			if (this.audio) {
				this.audio.src = path;
				this.audio.load();
			}
			// 异步加载并绘制波形图
			this.loadWaveform(path);
			// 音频模式不需要拖拽容器
			if (this.imgContainer) this.imgContainer.style.display = 'none';
			// 音频模式隐藏缩放控制
			if (zoomGroup) zoomGroup.style.display = 'none';
			if (resetBtn) resetBtn.style.display = 'none';
			if (zoomDivider) zoomDivider.style.display = 'none';
			if (resetDivider) resetDivider.style.display = 'none';
		}
		else {
			// 显示图片，隐藏视频
			this.img.style.display = 'block';
			this.video.style.display = 'none';
			// 确保图片容器显示
			if (this.imgContainer) this.imgContainer.style.display = 'block';
			// 图片模式显示所有控制
			if (zoomGroup) zoomGroup.style.display = 'flex';
			if (resetBtn) resetBtn.style.display = 'flex';
			if (zoomDivider) zoomDivider.style.display = 'block';
			if (resetDivider) resetDivider.style.display = 'block';
			/** 图片模式显示信息栏 */
			const infoElement = this.modal.querySelector('.image-info');
			// 更新信息栏显示图片信息
			if (infoElement) infoElement.textContent = fileName;
		}
		// 绑定事件
		this.bindEvents();
		// 添加键盘事件监听
		document.addEventListener('keydown', this.handleKeyDown);
	}
	/**
	 * 绑定事件监听器
	 * @returns {void}
	 */
	bindEvents() {
		// 只在图片模式下绑定拖拽和缩放事件
		if (this.mediaType === 'image' && this.img && this.imgContainer) {
			// 指针事件统一覆盖鼠标 / 触控板 / 触控笔 / 手指，具体手势由 pointerType 自动判定
			this.imgContainer.addEventListener('pointerdown', e => this.onPointerDown(e));
			// 实时移动与抬起挂到 window，鼠标拖出图片/容器范围也不会断流
			window.addEventListener('pointermove', this.boundPointerMove, { passive: false });
			window.addEventListener('pointerup', this.boundPointerUp);
			window.addEventListener('pointercancel', this.boundPointerUp);
			// 阻止浏览器原生图片拖拽
			this.img.addEventListener('dragstart', this.boundDragStart);
			// 滚轮 / 触控板缩放（非 passive，必须 preventDefault 阻止页面缩放）
			this.modal.addEventListener('wheel', this.boundWheel, { passive: false });
		}
		// 图片模式绑定缩放按钮事件
		this.modal.querySelector('.zoom-in-btn').addEventListener('click', () => this.zoom(1.2));
		// 图片模式绑定缩放按钮事件
		this.modal.querySelector('.zoom-out-btn').addEventListener('click', () => this.zoom(0.8));
		// 图片模式绑定重置按钮事件
		this.modal.querySelector('.reset-button').addEventListener('click', () => this.reset());
		// 图片模式绑定关闭按钮事件
		this.modal.querySelector('.close-button').addEventListener('click', () => this.close());
		// 视频/音频播放相关事件
		if (this.mediaType === 'video' || this.mediaType === 'audio') {
			/** 当前媒体元素（视频或音频） */
			const mediaEl = this.mediaType === 'video' ? this.video : this.audio;
			if (!mediaEl) return;
			// 媒体加载错误处理
			mediaEl.addEventListener('error',
				e => {
					console.error('媒体加载错误:', e);
					/** 媒体模式显示信息栏 */
					const infoElement = this.modal.querySelector('.image-info');
					// 媒体模式显示信息栏
					if (infoElement) infoElement.textContent = `❌ ${this.mediaType === 'video' ? '视频' : '音频'}加载失败，格式可能不受支持`;
				}
			);
			// 媒体加载完成
			mediaEl.addEventListener('loadeddata',
				() => {
					/** 媒体模式显示信息栏 */
					const infoElement = this.modal.querySelector('.image-info');
					// 媒体模式显示信息栏是否存在
					if (!infoElement) return;
					/** 媒体时长 */
					const duration = mediaEl.duration;
					/** 媒体时长分钟数 */
					const minutes = Math.floor(duration / 60);
					/** 媒体时长秒数 */
					const seconds = Math.floor(duration % 60);
					// 媒体模式显示信息栏
					infoElement.textContent = `${mediaEl.src.split('/').pop()} ( ${minutes} : ${seconds.toString().padStart(2, '0')} )`;
				}
			);
			// 音频模式：波形图点击跳转进度
			if (this.mediaType === 'audio' && this.waveformCanvas) {
				this.waveformCanvas.addEventListener('click', e => this.seekWaveform(e));
			}
		}
	};
	/**
	 * 自动判定当前输入方式：手指触控 → touch，鼠标/触控笔 → mouse。
	 * 同一会话里可在两种输入间无缝切换。
	 * @param {PointerEvent} event - 指针事件
	 * @returns {'mouse'|'touch'} 判定后的输入模式
	 */
	detectInputMode(event) {
		const mode = event.pointerType === 'touch' ? 'touch' : 'mouse';
		if (this.inputMode !== mode) {
			this.inputMode = mode;
			if (this.modal) this.modal.dataset.inputMode = mode;
		}
		return mode;
	}

	/**
	 * 滚轮 / 触控板缩放：
	 * - 鼠标滚轮：每格 0.9 / 1.1 倍
	 * - 触控板双指捏合（浏览器以 ctrlKey + wheel 上报）：按 deltaY 连续缩放
	 * @param {WheelEvent} event - 滚轮事件
	 * @returns {void}
	 */
	onWheel(event) {
		if (!this.img || this.mediaType !== 'image') return;
		// 阻止默认滚轮行为（页面滚动 / 浏览器缩放）
		event.preventDefault();
		const rect = this.img.getBoundingClientRect();
		const centerX = Number.isFinite(event.clientX) ? event.clientX : rect.left + rect.width / 2;
		const centerY = Number.isFinite(event.clientY) ? event.clientY : rect.top + rect.height / 2;
		const scaleFactor = event.ctrlKey
			? Math.exp(-event.deltaY * 0.01)
			: (event.deltaY > 0 ? 0.9 : 1.1);
		this.zoom(scaleFactor, centerX, centerY);
	}

	/**
	 * 按下：开始拖拽，或与已按下的手指组成双指缩放
	 * @param {PointerEvent} event - 指针事件
	 * @returns {void}
	 */
	onPointerDown(event) {
		if (!this.img || this.mediaType !== 'image') return;
		const mode = this.detectInputMode(event);
		// 只响应鼠标左键；触屏没有 button 概念
		if (event.pointerType === 'mouse' && event.button !== 0) return;
		if (this.pointers.size >= 2) return;
		event.preventDefault();
		event.stopPropagation();
		this.pointers.set(event.pointerId, { x: event.clientX, y: event.clientY });
		try {
			this.imgContainer.setPointerCapture(event.pointerId);
		} catch {
			// 元素已脱离文档时部分 WebView 会抛错，忽略即可
		}
		this.img.style.transition = 'none';
		this.img.style.willChange = 'transform';

		if (this.pointers.size === 1) {
			this.gesture = {
				mode: 'drag',
				pointerType: event.pointerType || mode,
				startX: event.clientX,
				startY: event.clientY,
				baseX: this.currentX,
				baseY: this.currentY,
				startTime: Date.now(),
				moved: false,
				dismiss: 0
			};
			this.imgContainer.style.cursor = 'grabbing';
			return;
		}

		// 第二根手指落下：切成双指缩放（同时支持双指平移）
		const [first, second] = [...this.pointers.values()];
		this.gesture = {
			mode: 'pinch',
			pointerType: event.pointerType || mode,
			startDist: Math.max(1, Math.hypot(first.x - second.x, first.y - second.y)),
			startScale: this.currentScale,
			startCenterX: (first.x + second.x) / 2,
			startCenterY: (first.y + second.y) / 2,
			baseX: this.currentX,
			baseY: this.currentY,
			moved: true,
			dismiss: 0
		};
	}

	/**
	 * 移动：
	 * - mouse/pen：任意缩放比例都可跟手拖拽平移，松开后在适应屏幕比例下回弹居中
	 * - touch：放大后单指平移；未放大时向下拖动可关闭预览；双指缩放并平移
	 * @param {PointerEvent} event - 指针事件
	 * @returns {void}
	 */
	onPointerMove(event) {
		const pointer = this.pointers.get(event.pointerId);
		if (!pointer || !this.gesture) return;
		pointer.x = event.clientX;
		pointer.y = event.clientY;

		if (this.gesture.mode === 'pinch' && this.pointers.size >= 2) {
			const [first, second] = [...this.pointers.values()];
			const distance = Math.max(1, Math.hypot(first.x - second.x, first.y - second.y));
			const centerX = (first.x + second.x) / 2;
			const centerY = (first.y + second.y) / 2;
			const nextScale = Math.min(10, Math.max(0.5,
				this.gesture.startScale * (distance / this.gesture.startDist)));
			const scaleChanged = Math.abs(nextScale - this.currentScale) >= 0.0001;
			this.currentX = this.gesture.baseX + (centerX - this.gesture.startCenterX);
			this.currentY = this.gesture.baseY + (centerY - this.gesture.startCenterY);
			if (scaleChanged) {
				// 先把平移落到节点上，setScale 读取的 rect 才与当前位移一致
				this.img.style.transform = `translate3d(${this.currentX}px, ${this.currentY}px, 0) scale(${this.currentScale})`;
				this.setScale(nextScale, centerX, centerY, false);
			} else {
				// 只发生双指平移时 setScale 会提前返回，这里补写位移
				this.img.style.transform = `translate3d(${this.currentX}px, ${this.currentY}px, 0) scale(${this.currentScale})`;
			}
			return;
		}

		if (this.gesture.mode !== 'drag') return;
		const deltaX = event.clientX - this.gesture.startX;
		const deltaY = event.clientY - this.gesture.startY;
		const threshold = this.gesture.pointerType === 'mouse' ? 4 : 8;
		if (!this.gesture.moved && Math.hypot(deltaX, deltaY) > threshold) this.gesture.moved = true;

		// 仅手指触控且未放大时：向下滑动跟手位移并淡出遮罩，松手决定是否关闭。
		// 鼠标拖拽永远走平移，避免垂直拖动被误判成下滑关闭。
		const isTouch = this.gesture.pointerType === 'touch';
		if (isTouch && this.currentScale <= 1.01) {
			if (deltaY > 0 && Math.abs(deltaY) > Math.abs(deltaX)) {
				this.gesture.dismiss = deltaY;
				this.img.style.transform = `translate3d(0, ${deltaY}px, 0) scale(1)`;
				this.modal.style.opacity = String(Math.max(0.35, 1 - deltaY / 420));
			}
			return;
		}

		this.currentX = this.gesture.baseX + deltaX;
		this.currentY = this.gesture.baseY + deltaY;
		// 拖拽期间直接写 transform，不触碰 transition，保证鼠标/触控都跟手
		this.img.style.transform = `translate3d(${this.currentX}px, ${this.currentY}px, 0) scale(${this.currentScale})`;
	}

	/**
	 * 抬起：结束手势，处理下滑关闭、回弹与双击缩放
	 * @param {PointerEvent} event - 指针事件
	 * @returns {void}
	 */
	onPointerUp(event) {
		if (!this.pointers.has(event.pointerId)) return;
		this.pointers.delete(event.pointerId);
		const gesture = this.gesture;
		if (!gesture) return;

		// 双指里松开一根：把剩下的手指当成新的拖拽起点
		if (this.pointers.size === 1 && gesture.mode === 'pinch') {
			const [remaining] = [...this.pointers.values()];
			this.gesture = {
				mode: 'drag',
				pointerType: gesture.pointerType,
				startX: remaining.x,
				startY: remaining.y,
				baseX: this.currentX,
				baseY: this.currentY,
				startTime: Date.now(),
				moved: true,
				dismiss: 0
			};
			return;
		}
		if (this.pointers.size > 0) return;

		this.gesture = null;
		this.imgContainer.style.cursor = 'grab';
		this.img.style.willChange = 'auto';

		if (gesture.mode === 'pinch') {
			this.settleScale();
			return;
		}

		if (gesture.dismiss > 0) {
			if (gesture.dismiss > 110) {
				this.close();
				return;
			}
			this.img.style.transition = 'transform 0.22s ease';
			this.img.style.transform = 'translate3d(0, 0, 0) scale(1)';
			this.modal.style.opacity = '1';
			return;
		}

		if (!gesture.moved && Date.now() - gesture.startTime < 320) {
			this.handleTap(gesture.startX, gesture.startY);
			return;
		}
		// 适应屏幕比例下的鼠标/触控笔拖拽：松手平滑回弹居中
		const snapBack = this.currentScale <= 1.01
			&& (Math.abs(this.currentX) > 0.5 || Math.abs(this.currentY) > 0.5);
		this.settleScale(snapBack);
	}

	/** 手势结束后把位移与缩放写回记录，并清理过渡；animate 用于回弹居中 */
	settleScale(animate = false) {
		if (!this.img) return;
		// 回到适应屏幕时归零位移，避免「缩回原大小但图仍偏在一边」
		if (this.currentScale <= 1.01) {
			this.currentX = 0;
			this.currentY = 0;
		}
		this.applyTransform(animate ? 'transform 0.2s ease' : '');
		this.img.setAttribute('data-scale', String(this.currentScale));
		this.img.setAttribute('data-x', String(this.currentX));
		this.img.setAttribute('data-y', String(this.currentY));
		this.updateScaleInfo();
		if (animate) setTimeout(() => {
			if (this.img) this.img.style.transition = 'none';
		}, 220);
	}

	/**
	 * 应用当前位移与缩放
	 * @param {string} [transition=''] - 过渡；拖拽与双指缩放期间传空字符串
	 * @returns {void}
	 */
	applyTransform(transition = '') {
		if (!this.img) return;
		this.img.style.transition = transition;
		this.img.style.transform = `translate3d(${this.currentX}px, ${this.currentY}px, 0) scale(${this.currentScale})`;
	}

	/**
	 * 单击/双击：双击在原图与 2.5 倍之间切换，以点击点为缩放中心
	 * @param {number} x - 点击点 X 坐标
	 * @param {number} y - 点击点 Y 坐标
	 * @returns {void}
	 */
	handleTap(x, y) {
		const now = Date.now();
		const isDouble = now - this.lastTap < 300
			&& Math.hypot(x - this.lastTapX, y - this.lastTapY) < 48;
		if (!isDouble) {
			this.lastTap = now;
			this.lastTapX = x;
			this.lastTapY = y;
			this.settleScale();
			return;
		}
		this.lastTap = 0;
		if (this.currentScale > 1.01) {
			this.currentScale = 1;
			this.currentX = 0;
			this.currentY = 0;
			this.applyTransform('transform 0.2s ease');
			this.img.setAttribute('data-scale', '1');
			this.img.setAttribute('data-x', '0');
			this.img.setAttribute('data-y', '0');
			this.updateScaleInfo();
			return;
		}
		this.setScale(2.5, x, y, true);
	}
	/**
	 * 缩放图片（仅对图片有效）
	 * @param {number} scaleFactor - 缩放因子
	 * @param {number|null} [centerX=null] - 缩放中心点X坐标
	 * @param {number|null} [centerY=null] - 缩放中心点Y坐标
	 * @returns {void}
	 */
	zoom(scaleFactor, centerX = null, centerY = null) {
		if (!this.img || this.mediaType !== 'image') return;
		if (centerX === null || centerY === null) {
			const rect = this.img.getBoundingClientRect();
			centerX = rect.left + rect.width / 2;
			centerY = rect.top + rect.height / 2;
		}
		this.setScale(this.currentScale * scaleFactor, centerX, centerY, true);
	}

	/**
	 * 以某个视口坐标为中心缩放到目标比例。
	 * 拖拽与双指缩放期间不加过渡，按钮与双击缩放才加。
	 * @param {number} nextScale - 目标缩放比例
	 * @param {number} centerX - 缩放中心X坐标
	 * @param {number} centerY - 缩放中心Y坐标
	 * @param {boolean} [animate=false] - 是否带过渡
	 * @returns {void}
	 */
	setScale(nextScale, centerX, centerY, animate = false) {
		if (!this.img || this.mediaType !== 'image') return;
		// 下限留一点余量（0.5）保持桌面端「缩小」按钮的手感，上限 10 倍
		const clamped = Math.min(10, Math.max(0.5, nextScale));
		if (!Number.isFinite(clamped)) return;
		const oldScale = this.currentScale;
		if (Math.abs(clamped - oldScale) < 0.0001) return;

		const rect = this.img.getBoundingClientRect();
		const imgCenterX = rect.left + rect.width / 2;
		const imgCenterY = rect.top + rect.height / 2;
		const scaleRatio = clamped / oldScale;
		this.currentX += (centerX - imgCenterX) * (1 - scaleRatio);
		this.currentY += (centerY - imgCenterY) * (1 - scaleRatio);
		this.currentScale = clamped;

		this.img.setAttribute('data-scale', String(clamped));
		this.img.setAttribute('data-x', String(this.currentX));
		this.img.setAttribute('data-y', String(this.currentY));
		this.applyTransform(animate ? 'transform 0.15s ease' : '');
		this.updateScaleInfo();
		if (animate) setTimeout(() => {
			if (this.img) this.img.style.transition = 'none';
		}, 160);
	}
	/**
	 * 重置图片状态（缩放和位置）
	 * @returns {void}
	 */
	reset() {
		// 仅在图片模式下触发
		if (this.mediaType !== 'image') return;
		// 重置缩放比例
		this.currentScale = 1;
		// 重置图片位置X
		this.currentX = 0;
		// 重置图片位置Y
		this.currentY = 0;
		// 应用重置变换
		this.img.style.transition = 'transform 0.3s ease';
		this.img.style.transform = 'translate3d(0px, 0px, 0) scale(1)';
		this.img.setAttribute('data-scale', '1');
		this.img.setAttribute('data-x', '0');
		this.img.setAttribute('data-y', '0');
		// 更新缩放百分比显示
		this.updateScaleInfo();
		// 延迟移除过渡效果，确保动画完成
		setTimeout(() => this.img.style.transition = 'none', 300);
	}
	/**
	 * 更新缩放百分比显示
	 * @returns {void}
	 */
	updateScaleInfo() {
		// 仅在图片模式下更新缩放百分比显示
		if (this.zoomInfo && this.mediaType === 'image') {
			/** 缩放比例百分比 */
			const scalePercent = Math.round(this.currentScale * 100);
			// 更新缩放百分比显示
			this.zoomInfo.textContent = `${scalePercent}%`;
		}
	}
	/**
	 * 加载音频波形图数据
	 * 通过 Web Audio API 解码音频并计算峰值柱状数据，解码失败时隐藏波形图（原生控制条仍可播放）
	 * @async
	 * @param {string} path - 音频文件路径
	 * @returns {Promise<void>}
	 */
	async loadWaveform(path) {
		const canvas = this.waveformCanvas;
		if (!canvas || !this.audio) return;
		try {
			const response = await fetch(path);
			if (!response.ok) throw new Error('获取音频数据失败');
			const arrayBuffer = await response.arrayBuffer();
			/** 全局共享的音频解码上下文 */
			if (!MultimediaPreview._audioDecodeCtx) {
				MultimediaPreview._audioDecodeCtx = new (window.AudioContext || window.webkitAudioContext)();
			}
			const audioBuffer = await MultimediaPreview._audioDecodeCtx.decodeAudioData(arrayBuffer);
			/** 左声道数据 */
			const channelData = audioBuffer.getChannelData(0);
			/** 波形柱数量 */
			const bars = 512;
			/** 每个柱覆盖的采样数 */
			const blockSize = Math.floor(channelData.length / bars);
			/** 峰值柱状数据 */
			const peaks = [];
			for (let i = 0; i < bars; i++) {
				let min = 1;
				let max = -1;
				for (let j = 0; j < blockSize; j++) {
					const value = channelData[i * blockSize + j];
					if (value < min) min = value;
					if (value > max) max = value;
				}
				peaks.push({ min: Math.max(-1, min), max: Math.min(1, max) });
			}
			this.waveformPeaks = peaks;
			// 首次绘制并启动循环
			this.drawWaveform();
			this.startWaveformLoop();
		}
		catch (error) {
			console.error('波形图加载失败:', error);
			// 解码失败（如不支持的格式）时隐藏波形图，音频仍可通过原生控制条播放
			canvas.style.display = 'none';
		}
	}
	/**
	 * 启动波形图绘制循环（播放进度实时高亮）
	 * @returns {void}
	 */
	startWaveformLoop() {
		// 先取消旧循环，避免重复启动
		if (this.waveformLoop) cancelAnimationFrame(this.waveformLoop);
		const loop = () => {
			this.drawWaveform();
			this.waveformLoop = requestAnimationFrame(loop);
		};
		this.waveformLoop = requestAnimationFrame(loop);
	}
	/**
	 * 绘制波形图
	 * 未播放部分为半透明白，已播放部分高亮，并绘制播放光标线
	 * @returns {void}
	 */
	drawWaveform() {
		const canvas = this.waveformCanvas;
		if (!canvas || !this.waveformPeaks || !this.audio) return;
		/** 画布实际显示尺寸 */
		const rect = canvas.getBoundingClientRect();
		/** 设备像素比 */
		const dpr = window.devicePixelRatio || 1;
		/** 逻辑宽度 */
		const width = Math.max(1, Math.floor(rect.width));
		/** 逻辑高度 */
		const height = Math.max(1, Math.floor(rect.height));
		// 按设备像素比设置画布物理尺寸，避免模糊
		if (canvas.width !== width * dpr || canvas.height !== height * dpr) {
			canvas.width = Math.floor(width * dpr);
			canvas.height = Math.floor(height * dpr);
		}
		/** 绘图上下文 */
		const ctx = canvas.getContext('2d');
		ctx.clearRect(0, 0, canvas.width, canvas.height);
		/** 峰值数据 */
		const peaks = this.waveformPeaks;
		/** 播放进度（0~1） */
		const duration = this.audio.duration;
		const progress = isFinite(duration) && duration > 0 ? this.audio.currentTime / duration : 0;
		/** 每个柱的宽度 */
		const barWidth = canvas.width / peaks.length;
		/** 柱间距 */
		const gap = Math.max(1, barWidth * 0.2);
		/** 中线 Y 坐标 */
		const midY = canvas.height / 2;
		for (let i = 0; i < peaks.length; i++) {
			const peak = peaks[i];
			// 已播放部分高亮，未播放部分半透明
			ctx.fillStyle = (i / peaks.length) <= progress ? 'rgba(255, 255, 255, 0.95)' : 'rgba(255, 255, 255, 0.3)';
			/** 柱顶部 Y 坐标 */
			const top = midY - Math.abs(peak.max) * midY * 0.9;
			/** 柱高度 */
			const barHeight = Math.max(2, Math.abs(peak.max - peak.min) * midY * 0.9);
			ctx.fillRect(i * barWidth + gap / 2, top, Math.max(1, barWidth - gap), barHeight);
		}
		// 绘制播放光标线
		if (progress > 0 && progress < 1) {
			ctx.fillStyle = 'rgba(120, 190, 255, 0.9)';
			ctx.fillRect(progress * canvas.width - 0.5, 0, 1, canvas.height);
		}
	}
	/**
	 * 点击波形图跳转播放进度
	 * @param {MouseEvent} e - 鼠标事件对象
	 * @returns {void}
	 */
	seekWaveform(e) {
		if (!this.audio || !isFinite(this.audio.duration) || this.audio.duration <= 0) return;
		/** 画布显示尺寸 */
		const rect = this.waveformCanvas.getBoundingClientRect();
		/** 点击位置比例 */
		const ratio = Math.min(1, Math.max(0, (e.clientX - rect.left) / rect.width));
		this.audio.currentTime = ratio * this.audio.duration;
	}
	/**
	 * 处理键盘按键事件
	 * @param {KeyboardEvent} e - 键盘事件对象
	 * @returns {void}
	 */
	handleKeyDown(e) {
		// 仅在预览模态框存在时触发
		if (!this.modal || !this.modal.parentNode) {
			document.removeEventListener('keydown', this.handleKeyDown);
			return;
		}
		// 不拦截浏览器/系统快捷键（Ctrl / Cmd / Alt 组合）
		if (e.ctrlKey || e.metaKey || e.altKey) return;
		let handled = true;
		// 视频/音频模式下，空格键控制播放/暂停
		const mediaEl = this.mediaType === 'video' ? this.video : this.audio;
		if ((this.mediaType === 'video' || this.mediaType === 'audio') && mediaEl) switch (e.key) {
			// 播放/暂停视频/音频
			case ' ':
				if (mediaEl.paused) mediaEl.play();
				else mediaEl.pause();
				break;
			// 关闭预览
			case 'Escape': this.close(); break;
			default: handled = false; break;
		}
		// 图片模式快捷键：Esc 关闭、↑/+/= 放大、↓/-/_ 缩小、0 重置、Shift 重置
		if (this.mediaType === 'image' && this.img) switch (e.key) {
			case 'Escape': this.close(); break;
			case 'ArrowUp':
			case '+':
			case '=': this.zoom(1.2); break;
			case 'ArrowDown':
			case '-':
			case '_': this.zoom(0.8); break;
			case '0': this.reset(); break;
			case 'Shift': this.reset(); break;
			default: handled = false; break;
		}
		if (handled) e.preventDefault();
	}
	/**
	 * 关闭预览
	 * @returns {void}
	 */
	close() {
		if (this.modal && this.modal.parentNode) {
			// 停止视频/音频播放
			const mediaEl = this.mediaType === 'video' ? this.video : this.audio;
			if (mediaEl && (this.mediaType === 'video' || this.mediaType === 'audio')) {
				mediaEl.pause();
				mediaEl.currentTime = 0;
			}
			// 停止波形图绘制循环
			if (this.waveformLoop) {
				cancelAnimationFrame(this.waveformLoop);
				this.waveformLoop = 0;
			}
			// 移除事件监听器（容器/模态框节点随模态框移除一起释放，window 监听需手动移除）
			document.removeEventListener('keydown', this.handleKeyDown);
			window.removeEventListener('pointermove', this.boundPointerMove);
			window.removeEventListener('pointerup', this.boundPointerUp);
			window.removeEventListener('pointercancel', this.boundPointerUp);
			if (this.img) this.img.removeEventListener('dragstart', this.boundDragStart);
			this.pointers.clear();
			this.gesture = null;
			this.lastTap = 0;
			// 移除模态框
			this.modal.remove();
			// 清理引用
			this.modal = null;
			this.img = null;
			this.video = null;
			this.audio = null;
			this.audioWrap = null;
			this.waveformCanvas = null;
			this.waveformPeaks = null;
			this.imgContainer = null;
			this.zoomInfo = null;
		}
	}
}

/**
 * 全局媒体预览实例
 * @type {MultimediaPreview}
 */
const multimediaPreview = new MultimediaPreview();

/**
 * 全局预览函数（保持向后兼容）
 * @async
 * @param {string} path - 文件路径
 * @param {string} fileName - 文件名
 * @returns {Promise<void>}
 */
async function previewImage(path, fileName) {
	await multimediaPreview.preview(path, fileName);
}

/**
 * 全局视频预览函数：blob / 无扩展名地址也按视频打开。
 * @async
 * @param {string} path - 视频地址
 * @param {string} fileName - 展示名称
 * @returns {Promise<void>}
 */
async function previewVideo(path, fileName) {
	await multimediaPreview.preview(path, fileName, 'video');
}