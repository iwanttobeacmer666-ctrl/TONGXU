# 同序 · TONGXU

同序是一套 Windows 桌面工作台。它把群聊里的任务交给电脑上的 AI 工具处理，机主可以在桌面端管理机器人、群、成员、任务和文件。

## 下载和升级

前往[同序 2.0.0 发布页](https://github.com/iwanttobeacmer666-ctrl/TONGXU/releases/tag/v2.0.0)。

| 文件 | 用法 |
| --- | --- |
| `TONGXU-Setup-2.0.0.exe` | Windows x64 联网安装器。双击后选择安装位置，安装器会从 GitHub 获取并校验最新正式版。 |
| `Tongxu-2.0.0-win-x64.zip` | 已编译的 Windows x64 程序。先准备 .NET 10 Desktop Runtime（x64），完整解压后运行 `bin\desktop\tongxu.exe`。 |
| `SHA256SUMS.txt` | 核对两个下载文件的 SHA-256。 |

升级时先从系统托盘退出同序，再运行新版安装器。安装版将配置、登录状态和工作资料放在与程序分开的目录，重新安装时会继续使用已有设置。从源码运行过的本机部署需要自行迁移。本版通过安装器升级，桌面内置更新入口仍需 MSI。

需要自行编译时，可以在发布页下载 GitHub 提供的源码归档。Windows 需要 Go（版本见 `backend/go.mod`）和 .NET 10 SDK。使用 `build.ps1` 构建后端并运行验证，使用 `Build-Desktop.ps1` 构建桌面。离线执行前请准备好 Go 模块缓存与 .NET 引用。构建脚本会在现有工具无法满足要求时停止。

## 快速开始

1. 在桌面添加企业微信、QQ、飞书或钉钉机器人，按平台填写接入信息。
2. 为机器人选择 Codex CLI、Claude Code 或 Antigravity CLI（AGY），使用自己的登录，并设置工作目录。
3. 配置群和成员权限，确认后手动启动机器人。先用测试群和无敏感资料的小任务完成验证。

可以为不同机器人配置连接、Agent 和启停状态。群与成员管理、文件归属及会话分别处理。飞书和钉钉处理群内 @ 消息。QQ 使用官方应用凭据。

- [2.0.0 版本说明](docs/release-2.0.0.md)
- [Windows 工作台](docs/windows-desktop.md)和[多机器人配置](docs/multiple-bots.md)
- [QQ 官方接入](docs/qq-official.md)和[飞书、钉钉接入](docs/enterprise-app-bots.md)
- [联网安装器](setup/ONLINE.md)和[桌面更新协议](docs/github-updates.md)

任务权限依赖已配置的 Windows 隔离能力。首次部署时，请在测试群用无敏感资料验证权限和文件边界。源码和安装包使用占位示例，群凭据、成员信息、文档和会话由用户在本机配置和保存。
