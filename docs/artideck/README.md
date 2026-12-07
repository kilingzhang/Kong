# Artideck 存档

Artideck（[Innei/artideck](https://github.com/Innei/artideck)，旧名 Ryugi）曾是 Kong 里唯一的插件，用来生成和评审文档、画板、幻灯片等可视化内容。2026-12-07 它和整套插件系统一起从 Kong 移除。这个目录是仓库里唯一保留它相关内容的地方。

浏览器直接打开 [index.html](index.html) 可以阅读全部内容的网页版。

## 文档

| 文档 | 内容 |
| --- | --- |
| [integration.md](integration.md) | 移除前最后一版集成规格（英文） |
| [extension-bundle-design.md](extension-bundle-design.md) | 插件系统最初的架构与协议设计（英文） |
| [designs/translation-plugin.md](designs/translation-plugin.md) | 用 Artideck 撰写的会话翻译设计稿 |
| [designs/worktree-alignment.md](designs/worktree-alignment.md) | 用 Artideck 撰写的 Git worktree 设计稿 |

## 移除了什么

- 插件系统本体：下载、安装、更新、启停、卸载，以及后台进程和网页预览代理。
- Artideck 专属功能：评审意见回传给会话、局域网访问、命令行别名、技能挂载。
- 界面：插件设置页、侧栏入口、对话里的作品卡片和评审卡片、右侧面板的插件标签页、独立操作窗口。
- 命令行 `kong plugin`，以及服务状态里的插件信息。

## 保留了什么

- **会话翻译**：现在是内置功能，在「设置 → 工具」里开关。已有的配置和译文缓存照常使用。
- **内置浏览器**：右侧面板和手机端的网页浏览，代码移到 `internal/ui/browser`。
- **旧聊天记录**：历史里的插件事件仍显示为一行可读的提示，不会露出原始标记。

## 旧版本留下的东西

最干净的做法是先在旧版 Kong 里卸载 Artideck（完整卸载），再更新到新版。

如果已经直接更新，下面这些文件不会再被使用，可以手动删除。路径相对于 Kong 的数据目录：

- `extensions/`
- `extensions-data/artideck/`（只删这个子目录，`extensions-data/` 里可能还有旧版翻译数据）
- `bin/` 下的 `artideck`、`adeck`、`ryugi`、`__kong_artideck_open`、`__kong_artideck_hook`、`__kong_ext_open`

各个项目里的 `.artideck/` 文件夹是你自己的作品，Kong 不会删除它们。

## 找回代码

最后一个包含完整实现的提交是 `7ca95e22`：

```sh
git ls-tree -r --name-only 7ca95e22 | grep -iE 'artideck|/ext_|ui/extensions|plugin'
git show 7ca95e22:internal/kongd/ext_artideck_driver.go
```

两份设计稿的原始 Artideck 文件在 `f7332dba^:.ryugi/artifacts/document/`。

## 署名

Artideck 由 [Innei](https://github.com/Innei) 开发，许可见其[上游许可文件](https://github.com/Innei/artideck/blob/main/LICENSE)（`Artideck-1.1 AND MIT`）。Kong 只在安装时下载官方发布包，仓库里没有附带或修改过它的源码和技能文件。
