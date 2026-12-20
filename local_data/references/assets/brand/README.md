# 星月智能 · 品牌资产

> 主标志是"月牙 + 四芒星 + 双星轨道"：月牙代表月华，四芒星代表星月智能的推理核心，轨道两端的青绿与蓝色小星代表月华 / 琉璃双人格共用一套引擎与记忆。

## 文件

| 文件 | 用途 |
|---|---|
| `logo-mark.svg` | 主标志，矢量，透明底，适合 README、应用图标、仓库头像 |
| `logo-mark-512.png` / `logo-mark-1024.png` | 主标志位图，透明圆角，适合社交头像与商店素材 |
| `logo-lockup-light.svg` / `.png` | 浅色背景字标（标志 + 中英文名）；PNG 自带白底 |
| `logo-lockup-dark.svg` / `.png` | 深色背景字标；PNG 自带深空墨渐变底 |
| `lunar-avatar.png` | 月华头像，仅作人格介绍与文档配图，不替代主标志 |

README 用 `<picture>` 按深浅色主题切换字标：

```html
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="local_data/references/assets/brand/logo-lockup-dark.svg">
  <img src="local_data/references/assets/brand/logo-lockup-light.svg" alt="星月智能" width="480">
</picture>
```

## 颜色

| 名称 | 色值 | 用途 |
|---|---|---|
| 深空墨 | `#0D1420` / `#172238` / `#24324D` | 标志底色 |
| 月华金 | `#FFD27A` / `#D99A3E` | 月牙、主星 |
| 轨道青 | `#7EE0C6` | 轨道、琉璃侧星 |
| 星蓝 | `#4DB8FF` | 轨道、月华侧星 |
| 星尘紫 | `#D9C2FF` | 点缀 |
| 表情粉 | `#FFB8D8` | 点缀 |

## 使用规则

- 最小尺寸：屏幕 24px，印刷 8mm；小于该尺寸只使用 `logo-mark`。
- 留白：标志四周至少保留标志宽度的 1/4，不贴边、不加描边。
- 不拉伸、不旋转、不改变月牙与双星的位置关系。
- 不把标志放进高饱和渐变底；深色底用深色字标，浅色底用浅色字标。
- 不用月华头像替代主标志；头像只用于"人格介绍"语境。
