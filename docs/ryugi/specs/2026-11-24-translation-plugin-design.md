# Kong 通用会话翻译插件设计规范（参考 Phrase）

在 Kong 的会话网关与客户端层建立不侵入 Agent Hook 的通用翻译插件能力与官方内置会话翻译插件（支持按单 Session 与按 Agent 维度开启、客户端 Preferences 与系统 Keychain 凭据、自动拉取 `/models` 列表首选模型、以及 `kongd` 通用 Sidecar 覆盖层缓存与多端同步）。

- Design: `.ryugi/artifacts/document/translation-plugin/doc.xml`
- Read: `ryugi get --artifact document/translation-plugin --detail --project-dir /Users/dev/Kong`
- Boards: none
- Approved: 2026-11-24
