# 星月智能 · 视觉版用户文档

「星图手帖 / The Astral Field Guide」：深空夜色底 + 月华金轨道线 + 编辑杂志式排版。每章一个「星域」主色，配一张真实项目插画。

每页是一份固定宽 1280px 的完整 HTML（无脚本），克隆后直接用浏览器打开即可阅读；页面字体与插画引用豆包 CDN（HTTPS），首次打开需要联网。仓库根 `README.md` 直接铺开八页整页长截图（`pages/` 下的 1280px 宽 JPG），不依赖网络。

| 顺序 | 文件 | 内容 |
| :---: | :--- | :--- |
| 00 | [`00-readme.html`](00-readme.html) | 自述：她是谁、能做什么、为什么长这样 |
| 01 | [`01-overview.html`](01-overview.html) | 认识星月智能：双人格、能力清单、配置、设计取舍 |
| 02 | [`02-guide.html`](02-guide.html) | 使用指南：启动、界面、日常用法、手机访问、退出 |
| 03 | [`03-capabilities.html`](03-capabilities.html) | 能力详解：图像、音乐、语音、视频、文件、联网、扩展、记忆 |
| 04 | [`04-models.html`](04-models.html) | 模型与性能：模型分工、显存规则、上下文与快照、调优 |
| 05 | [`05-data-privacy.html`](05-data-privacy.html) | 数据与隐私：目录、隐私、记忆机制、句柄、自动清理 |
| 06 | [`06-troubleshooting.html`](06-troubleshooting.html) | 故障排查与限制：常见问题、显存排查、已知边界、升级 |
| 附录 | [`07-appendix.html`](07-appendix.html) | 配置参考：models.yaml 字段与用途绑定、general.yaml 默认值、术语表 |

文字版用户文档在上一层目录 [`../README.md`](../README.md)，开发文档在 [`../dev/README.md`](../dev/README.md)。Lunar-QuadCore 0.8B（PR11）工具模型的同风格视觉版模型文档在 `environment/training/docs/priori_routing/visual-docs/`。

排版源与生成脚本在 `environment/test/visual-docs/`（不随仓库分发）：每页一个 `p*.mjs`，共享样式与构建、量测脚本为 `shared.mjs`、`build.mjs`、`measure.mjs`。

> 2026-12-28 随 PR11 与联网检索重构同步更新：03 联网检索、04 模型表与 `Lunar-QuadCore 0.8B` 说明、附录配置默认值与术语表。