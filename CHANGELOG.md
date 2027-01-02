# Changelog

All notable changes to Serval will be documented in this file. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project adheres to [Semantic Versioning](https://semver.org/).

## [0.16.0] - 2027-01-02

### Added · 新增

- **MyGo 1.0 beta.20 全面升级与原生系统能力集成 / MyGo `v1.0.0-beta.20` Upgrade & Native System Integrations**：
  - **更新自动回滚与优雅退出 / Automatic Update Rollback & Clean Shutdown**：启动阶段接入 `mygo.Updater.JudgeStart()` 与 `RolledBack()` 异常回滚提示，版本比较复用 `mygo.CompareUpdateVersions`；退出收尾并行关闭终端并调用 `terminal.WaitClosed` 等待本地子进程退出，清理防休眠与任务栏进度条。
  - **系统电源、网络与任务栏进度联动 / System Power, Network & Taskbar Progress Hooks**：安全设置新增仅本机生效的“锁屏或休眠时立即锁定保险库”（`lockOnSleep`）；系统唤醒或网络从离线恢复在线时立即取消退避定时器触发自动重连、唤醒保活探测与失败同步重试；文件传输、应用内更新下载与批量执行期间自动持有 `KeepAwake` 防休眠并汇总显示任务栏 / Dock `SetProgressBar` 进度。
  - **同步文件夹事件监听与虚拟化列表 / Event-Driven Sync Watching & Virtualized Lists**：同步文件夹改用 `mygo.WatchFiles` 监听变更并保留轮询回退；命令历史与命令面板迁移至 `ui.List` 虚拟化渲染，大幅降低大列表开销；设计令牌新增独立 `MenuHighlight` / `MenuHighlightText`（WCAG AA ≥ 4.5:1）。
  - **终端与 AI 交互增强 / Terminal & AI UX Enhancements**：终端新增最低文字对比度（`terminalMinContrast`，即时应用）、临时字号缩放（`OnZoom`，不覆盖保存字号）、跨分片 OSC 7 目录跟踪（`OnDirChange`）、查找栏 `Cmd+G` / `F3` 快捷跳转与无障碍角色；接入 `terminal.Options.OnText` 补齐本地终端只读锁对输入法/纯文本的拦截，并支持本地终端作为广播源镜像输入法提交文字；AI 流式未闭合代码块（`CodeBlockView.Open`）自动禁用复制/存为片段/插入终端按钮。
  - **跨平台构建与底座提升 / Cross-Platform Builds & Foundation**：获得 `libghostty-vt` 输出崩溃修复与 Android/iOS 预编译产物（`egoist/mygo#4349` 已解决）、Linux GTK 4.6+（Ubuntu 22.04 / Debian 12）与 Wayland 托盘激活支持、Windows 托盘安装程序自动退出与首字 IME 修复，并在 macOS / Linux / Windows 发布构建全面启用 `-tags=mygo_nowebview` 缩减包体。
- **默认系统托盘、服务器监控表格与容器管理完善 / Default System Tray, Server Monitor Table & Container Management**：系统托盘与关窗常驻后台默认开启（兼容旧配置迁移）；完善服务器监控明细表格与 Docker / Podman 远程容器管理体验。

### Fixed · 修复

- **安全边界、核心并发与跨平台稳定性全面修复 / Security Boundaries, Concurrency & Cross-Platform Hardening**：完成 P0/P1 安全与并发竞态治理（AI/MCP 安全边界、只读锁、`zmodemConn`、同步、SSH Agent、更新器外链校验、凭证安全）；修复 `fileDiffState.reset()` 在 `DialogBase` 退场残影层绘制旧 `blocks` 时的越界 panic；修复托盘配置迁移、关窗恢复、全局热键注册、`dragout` 取消时机、TOTP 周期上限以及 Windows 下录制文件权限与 SSH Agent 端点测试问题。

## [0.15.0] - 2026-12-25

### Added · 新增

- **AI Agent 安全与交互全面升级（P0 / P1 / P2） / AI Agent Safety, Approval & UX Upgrade (P0 / P1 / P2)**：新用户默认采用平衡确认模式（非生产只读自动放行，变更与高危操作逐条确认，`device.json` 新增 `aiModeSet`）；行内 AI 补齐主机 `AIPolicy`（只读/禁用/仅本地）、自定义脱敏与 Denylist 拦截；支持规则正则与 CIDR 保存前逐行校验、实时规则测试器（含模拟生产主机）与加密同步的持久化主机放行规则（`settings.aiPermissionGrants`，「此主机记住」）；单槽审批升级为 FIFO 审批队列与超时自动拒绝（内置 5 分钟 / MCP 120 秒）；抽离 `revalidateEditedExecCommand` 统一复检 `ssh_exec` / `exec_start` / `multi_host_exec` / `terminal_insert` 编辑后的命令；新增会话级私有 IP / 自定义 CIDR 可逆占位符（`[IP_N]`，私钥/Token 仍严格单向脱敏）、`/plan` 规划先行审核流（Plan Review）、对外 MCP 临时空闲自动关闭模式与 Claude Code / Codex / Cursor·JSON 一键配置复制；顶栏消除只读策略矛盾标签、新增生产保护横幅、独立软拦截状态（`toolSoftGuarded`）、工具决策来源标签与可筛选操作审计日志。Balanced Confirm default mode (`aiModeSet`), inline AI policy/redaction/denylist enforcement, regex & CIDR validation on save, live rule tester, synced per-host permission grants (`settings.aiPermissionGrants`), FIFO approval queue with timeouts, unified post-edit command revalidation, reversible session-scoped private IP/CIDR placeholders (`RedactSession`, secrets remain strictly one-way redacted), `/plan` review workflow, temporary idle-shutdown MCP mode with Claude Code/Codex/Cursor·JSON one-click config copy, unified read-only lock pill, production guard banner, dedicated `toolSoftGuarded` state, decision tags, and filterable audit log.
- **跨主机脱敏命令历史与一键存为片段 / Redacted Cross-Host Command History**：新增保险库加密同步的 `cmdhistory` 记录（最多 300 条，去重计数置顶，自动脱敏并跳过空格开头与密码提示行），支持 `⌘R` 按全部/当前主机检索插入或一键存为代码片段。Added vault-encrypted `cmdhistory` with automatic redaction, leading-space and password-prompt filtering, `⌘R` search across all or current host, and one-click save as snippet.
- **asciinema v2 会话录制与内置回放器 / asciinema v2 Session Recording & Built-in Player**：支持远程终端录制为 `.cast` 文件并在内置播放器中播放、暂停、重播与进度查看（后台读取防卡顿）。Added asciinema v2 `.cast` recording for remote sessions with a built-in playback dialog (background file loading, play/pause/restart).
- **远程容器管理与 Tailscale 自动发现 / Remote Docker/Podman Containers & Tailscale Discovery**：支持列出远程宿主机 Docker / Podman 容器并快捷进入容器终端或查看日志；支持自动发现本机 Tailscale 在线节点并一键 SSH 连接（含 Windows 默认路径）。Added remote Docker/Podman container inspection, shell attach, and log viewing, plus Tailscale peer discovery with one-click SSH connection.
- **桌面集成、SFTP 进阶与 MyGo beta.16 / Desktop Integration, SFTP Enhancements & MyGo beta.16**：新增系统通知与 OSC 133 命令完成提示、系统托盘与全局热键、终端只读锁定、SFTP 双栏目录对比/远程打包/属性查看、流式下载 `Files.DownloadTo` 与 `FilePromise` 远程普通文件一次拖出、监控下钻进程/端口、端口转发一键打开浏览器；升级 MyGo 至 `v1.0.0-beta.16`，中英文双语词条扩充至 `2,447` 条。Added desktop notifications & OSC 133 prompts, tray & global hotkey, read-only terminal lock, SFTP dir diff/archive/properties, `Files.DownloadTo` + `FilePromise` single-drag remote downloads, monitor process/port drill-down, open-in-browser for port forwards, MyGo `v1.0.0-beta.16`, and `2,447` bilingual catalog keys.

### Fixed · 修复

- **v0.15 整体审查修复 / Comprehensive v0.15 Review Fixes**：锁库清理系统通知残留与 AI 审批通知正文脱敏；`/tmp` 打包使用 `umask 077` 并在失败时清理半成品；只读窗格阻断文件拖放；`cmdhistory` 锁库前落盘与补充中文密码提示关键词；修复 macOS/BSD/Alpine `ps` 回退分组、托盘原生菜单实时刷新、双栏目录对比 `Memo` 共享性能与窄窗 Diff 弹窗布局。Hardened lock-time notification cleanup & approval body redaction, `umask 077` archiving with cleanup, read-only drop blocking, `cmdhistory` flush-on-lock and Chinese password prompt checks, BSD/macOS/Alpine `ps` fallback grouping, live tray refresh, memoized SFTP dir diff, and narrow-window Diff layout.
- **macOS `FilePromise` 多选用例修饰键修复 / Fixed macOS Multi-Select Modifier in `FilePromise` Tests**：将 `drawertransfer_test.go` 两处 `ui.Ctrl` 改为 `chromeShortcut()`，修复 macOS 下 Cmd 多选测试失败。Replaced hardcoded `ui.Ctrl` with `chromeShortcut()` in two `drawertransfer_test.go` tests for macOS Cmd multi-select.

## [0.14.0] - 2026-12-24

### Added · 新增

- **跨设备同步工作区模板（Workspaces / `W1`） / Synced Workspace Templates (`W1`)**：新增 `workspace` 保险库记录与“工作区”管理面板；支持一键保存当前窗口的多标签与分屏树布局、手工编排单窗格 / 左右 / 上下 / 四宫格预设、一键追加或二次确认替换启动（支持同主机多标签并行拨号、本地终端分屏恢复、可选自动展开监控栏与缺失主机提示）。Added the `workspace` vault record and Workspaces panel to save the current multi-tab/split layout or compose presets (single, side-by-side, stacked, 2×2 grid) and launch them in one click (append or confirmed replace, parallel multi-tab dials, local split restore, optional auto-monitor, and missing-host notices).
- **内置 SSH Agent（`K1`） / Built-in SSH Agent (`K1`)**：纯 Go 实现跨平台本机 SSH Agent（Unix socket / Windows Named Pipe，仅当前用户权限并拒绝远程 SMB 客户端），支持按密钥开关暴露保险库私钥与 OpenSSH 证书、签名审批弹窗（默认拒绝）与内存审计日志、锁库即清空撤销，并可选透传系统 `ssh-agent`（兼容 FIDO2 `sk-*` 硬件密钥，零 CGO）。Added a pure-Go cross-platform local SSH Agent (Unix socket / Windows Named Pipe with current-user ACLs and remote SMB rejection) featuring per-key opt-in for vault keys and OpenSSH certificates, optional signing approval dialogs (default deny), an in-memory audit log cleared on vault lock, and optional system `ssh-agent` passthrough for FIDO2 `sk-*` keys with zero CGO.
- **双栏 SFTP 进阶：多选批量操作、断点续传与跨主机直传（`P7`） / Advanced Dual-Pane SFTP: Multi-Select Batch Ops, Resume & Server-to-Server Copy (`P7`)**：支持文件列表多选（`⌘`/`Ctrl` 点选、`Shift` 连选、全选与底部紧凑批量栏）批量上传 / 下载 / 改权限 / 删除；支持单文件大传输暂停 / 继续与断点续传（`.part` / `.serval-part-*` 源校验、取消/移除自动清理）；左侧栏可切换为另一台已连接 SSH 会话，实现零本地磁盘落盘的 Server-to-Server 流式直传（单文件、递归文件夹、双向批量与同名覆盖确认）。Added multi-select (`⌘`/`Ctrl` click, `Shift` range, select-all, bottom compact batch toolbar) for batch upload/download/chmod/delete, pause/resume and resumable single-file transfers (source validation and `.part` / `.serval-part-*` cleanup on cancel/dismiss), and switching the left pane to another connected SSH session for zero-local-disk Server-to-Server streaming copies (files, recursive folders, bidirectional batches, and overwrite confirmation).
- **本地终端 Profile、分组/标签并发批量执行与单主机主题（`T8`） / Local Terminal Profiles, Group/Tag Batch Snippet Execution & Per-Host Themes (`T8`)**：支持仅存本机 `device.json` 的本机终端 Profile（自定义 Shell 命令与参数、平台预设自动探测、默认工作目录与环境变量、标签栏下拉 / 右键、`+` 子菜单、命令面板及分屏 / 复制 / 重连保留）；新增按分组 / 标签并发执行代码片段（最多 4 路 `ExecContext`，零 Token，优先复用已打开 SSH 会话，含生产机强制二次确认、取消 / 重试与复制汇总报告）；支持单主机手动覆盖终端配色主题（生产主机不默认强制变红）；中英文双语目录扩充至 `2,169` 个词条。Added device-local terminal profiles (`device.json` with custom shell commands/args, detected presets, working directory, env vars, tab-bar dropdown/context menu, `+` submenu, palette entries, and split/duplicate/reconnect retention), concurrent group/tag snippet batch execution (up to 4 `ExecContext` workers, zero tokens, reusing live SSH tabs, mandatory production confirmation, cancel/retry, and copyable report), optional manual per-host terminal theme overrides (production hosts are not forced red), and expanded bilingual localization to `2,169` catalog keys.

### Fixed · 修复

- **后台主线程回调派发与响应式竞态加固 / Hardened Main-Thread Dispatch & Reactive Race Guards**：将 `app.post` 收口为原子指针派发（`setPost`/`hasPost`/`post`），修复窗口生命周期边界与 `DynamicOn` 并发竞态；CI 检查与发布流水线补充根包并发竞态检查。Consolidated `app.post` behind atomic pointer dispatch (`setPost`/`hasPost`/`post`), fixing window lifecycle boundaries and `DynamicOn` concurrency races while adding root-package `-race` checks to the Check and Release workflows.

## [0.13.0] - 2026-12-23

### Added · 新增

- **内置文本编辑器升级（语法高亮、查找替换、撤销重做） / Upgraded Built-In Text Editor (Syntax Highlighting, Find/Replace, Undo/Redo)**：内置编辑器迁移至 `ui/editor` + `ui/syntax`，支持自动语法高亮与语言徽章、查找替换、撤销重做、状态栏与冷调靛蓝主题。Migrated the built-in text editor to `ui/editor` + `ui/syntax` with automatic syntax highlighting and language badges, find/replace, undo/redo, a status bar, and the cool indigo theme.
- **可复用身份管理 / Reusable Identities**：新增 `identity` 保险库记录与“身份”管理面板，支持多台主机复用用户名、私钥、密码与 TOTP；连接成功后按“记住”写回原身份，删除时原子解除主机绑定并保留主机用户名。Added the `identity` vault record and Identities panel to share usernames, keys, passwords, and TOTP across hosts, writing updates back on remember and atomically unbinding hosts while preserving host usernames on deletion.
- **可选生物识别 / 系统用户验证解锁 / Optional Biometric & System Presence Unlock**：接入 `mygo.Secrets` 的 `SecretPresenceUser` 与 `Prompt` 验证解锁；开启后跳过无提示自动解锁，避免误触发系统验证弹窗。Integrated `mygo.Secrets` `SecretPresenceUser` and `Prompt` unlock flows, skipping silent auto-unlock when enabled to avoid unexpected system prompts.
- **OpenSSH 用户证书（`*-cert.pub`）认证与管理 / OpenSSH User Certificate (`*-cert.pub`) Auth & Management**：支持直连与跳板机 CA 签发用户证书登录（`ssh.NewCertSigner`）；密钥面板支持导入时自动预填同目录 `<key>-cert.pub`、手动选择/粘贴、列表状态徽章，以及详情页元数据查看与附加/更换/清除，证书加密保存在保险库中。Added CA-signed OpenSSH user certificate auth for direct and jump-host SSH (`ssh.NewCertSigner`), with sibling `<key>-cert.pub` auto-load, manual file pick/paste, status badges, metadata inspection, and attach/replace/clear actions stored in the encrypted vault.
- **全量中英文双语界面 / Full English & Simplified Chinese Localization**：主界面、表单、面板、双栏 SFTP、广播、同步、更新、密钥、OpenSSH 证书、设置、AI Agent、行内 AI、MCP 与 AI 设置页全部迁入 `locales/zh-Hans.json` 与 `locales/en.json`（共 `1,901` 个词条），并通过目录一致性与英文页面渲染测试验证。Localized the core UI, forms, panels, dual-pane SFTP, broadcast, sync, updater, keys, OpenSSH certificates, settings, AI Agent, inline AI, MCP, and AI settings across `1,901` catalog keys verified by parity and English rendering tests.

### Changed · 变更

- **升级至 MyGo `v1.0.0-beta.15` 与依赖更新 / Upgraded to MyGo `v1.0.0-beta.15` & Dependency Updates**：升级 MyGo 至 `v1.0.0-beta.15` 并适配新特性，同时升级 `golang.org/x/crypto` 至 `v0.62.0`、`github.com/yuin/goldmark` 至 `v1.8.8`。Upgraded MyGo to `v1.0.0-beta.15` along with `golang.org/x/crypto` `v0.62.0` and `github.com/yuin/goldmark` `v1.8.8`.
- **跨端引导与热点文件结构拆分 / Cross-Platform Bootstrap & Modular File Refactoring**：抽离跨端可复用的 `bootstrap.go`（`appBootstrapOptions`、`bootstrapApp`、`startAppLifecycle`、`shutdownApp`），并将 `app`、`settings`、`aipanel`、`view`、`aiagent`、`keyspanel`、`hostform` 与 `sync` 按职责拆分为共享状态/逻辑与桌面视图模块。Extracted `bootstrap.go` for cross-platform startup/lifecycle and split `app`, `settings`, `aipanel`, `view`, `aiagent`, `keyspanel`, `hostform`, and `sync` into clean shared state/logic and desktop view modules.
- **CI 门禁增强与基准重测 / Stronger CI Gates & Updated Benchmarks**：检查与发布流水线新增 Linux `lrzsz`（`rz`/`sz` 互通）与根包 UI 测试；重测微基准数据，并同步更新架构、存储、路线图（含 `M1` 移动端启动前置条件）与中英文 README。Added Linux `lrzsz` ZMODEM interop and root UI tests to Check and Release workflows, refreshed microbenchmarks, and synced architecture, storage, roadmap (including `M1` mobile preconditions), and bilingual READMEs.

### Fixed · 修复

- **窗格拆分异步目标校验与重连防护 / Hardened Pane Split Targeting & Reconnect Guards**：加固异步拆分前目标窗格捕获、重连或连接变更中止、空指针防护与失败回滚，在全部拆分入口补齐 `!reconnecting && !splitting` 守卫并新增回归测试。Hardened async pane split target capture, abort on reconnect/session change, nil guards, and focus rollback, adding `!reconnecting && !splitting` guards across all split entry points with regression tests.
- **测试稳定性与跨平台兼容修复 / Test Reliability & Cross-Platform Fixes**：修复侧栏键盘测试对 `22` 端口的隐含依赖、消除 `TestImportKeyFileAndConnect` 短口令与 base64 密文尾部的偶发碰撞，并修复 `TestCertificateAuthIntegration` 在 Windows 无 `/bin/sh` 时的兼容性问题。Removed the port-22 assumption in the sidebar keyboard test, eliminated random base64 tail collisions in `TestImportKeyFileAndConnect`, and fixed Windows compatibility in `TestCertificateAuthIntegration`.

## [0.12.1] - 2026-12-18

### Added · 新增

- **侧栏一键收起/展开与状态持久化 / Sidebar Collapse Toggle & Persistence**：在标签栏左侧常驻侧栏收起/展开图标按钮，与快捷键（`⌘\` / `Ctrl+Shift+\`）和命令面板统一入口；收起状态持久化到本机 `device.json` 并在下次启动时恢复。Added a persistent sidebar collapse/expand icon button on the left of the tab bar unified with the keyboard shortcut (`⌘\` / `Ctrl+Shift+\`) and command palette, persisting the collapsed state in `device.json` across restarts.

### Changed · 变更

- **升级至 MyGo `v1.0.0-beta.14` / Upgraded to MyGo `v1.0.0-beta.14`**：升级自 `v1.0.0-beta.11`，带来原生 UI 渲染与内存优化、macOS 外接显示器重连防冻结修复、Windows 首帧无白屏与 CJK 菜单字体回退修复、终端模式恢复与宽字符搜索高亮修复，以及应用内自更新清单元数据兼容性改进。Upgraded from `v1.0.0-beta.11`, bringing native UI rendering and memory optimizations, macOS display-reconnection freeze fixes, Windows first-frame and CJK menu font fallback fixes, terminal mode restoration and wide-character search highlight fixes, and updater manifest compatibility improvements.
- **安全与依赖更新 / Security & Dependency Updates**：升级 `github.com/klauspost/compress` 至 `v1.20.2`（修复 zstd `DecodeAll` 崩溃安全漏洞 `GHSA-fpmh-frq8-7rj8`）、`golang.org/x/crypto` 至 `v0.61.0` 与 `golang.org/x/net` 至 `v0.65.0`。Updated `github.com/klauspost/compress` to `v1.20.2` (fixing zstd `DecodeAll` crash advisory `GHSA-fpmh-frq8-7rj8`), `golang.org/x/crypto` to `v0.61.0`, and `golang.org/x/net` to `v0.65.0`.

## [0.12.0] - 2026-12-12

### Added · 新增

- **首页快捷入口与最近连接 / Home Shortcuts and Recent Hosts**：没有打开标签时，首页提供添加主机、本地终端和命令面板，并列出最多五台最近主机。名称与地址分行显示，悬停可看全文；窗口较矮时可以滚动到最后一行。The empty workspace offers add-host, local terminal, and command palette actions plus up to five recent hosts, with names and addresses on separate lines and scrolling when the window is short.
- **命令面板范围、编辑与会话定位 / Palette Scopes, Edit, and Session Targeting**：搜索框可用 `⌘1`–`⌘5`（Windows / Linux 为 `Ctrl+Shift+1`–`5`）只看全部、主机、会话、片段或操作；选中主机或片段后 `⌘E` 直接编辑。侧栏筛选可带入面板，同名会话按标签编号区分，会话列表保持搜索框位置。Palette search can limit results to all, hosts, sessions, snippets, or actions, edit the selected host or snippet, carry the sidebar filter in, and distinguish same-named sessions by tab.
- **主机移动撤销 / Undo Host Moves**：拖动或用菜单跨组移动后，8 秒内可撤销最近一次位置调整；相关分组顺序已经变化，或保险库已锁定时，不恢复。A host drag or menu move can be undone within 8 seconds unless the affected group order changed or the vault is locked.

### Changed · 变更

- **明暗外观与操作按钮 / Light and Dark Appearance and Action Buttons**：浅色为天蓝侧栏、白色工作区、雾灰输入框和墨黑主按钮；深色为夜蓝侧栏、石墨面板和浅色主按钮。终端主题、生产环境红色和离线灰度保持不变，常规按钮改走 `design.Button`。Light mode uses a sky-blue sidebar, white workspace, gray fields, and near-black primary buttons; dark mode uses a navy sidebar, graphite panels, and light actions. Terminal themes, production red, and offline gray stay as they were.
- **设置与配置表单 / Settings and Config Forms**：六个设置页与主机、密钥、代理、转发、片段表单共用分组、滚动避让和折叠配置。标题、导航和操作区保持固定，短窗正文独立滚动。安全规则、MCP、高级选项、串口和同步步骤可折叠，草稿在折叠和切换分页后保留。Settings and the host, key, proxy, forward, and snippet forms share grouped scrolling and disclosures. Titles and actions stay fixed, and drafts survive collapsing and page switches.
- **搜索、焦点与 AI 跟随 / Search, Focus, and AI Follow**：侧栏和命令面板支持多词与精确标签组合筛选。关闭 AI 或文件抽屉后，焦点回到原终端。AI 回复随输出增长和窗口变化跟到底部，向上滚动后保留位置。Sidebar and palette search combine terms and exact tags. Closing the AI or file drawer returns focus to the terminal. AI output follows the end until the user scrolls away.
- **升级至 MyGo `v1.0.0-beta.11` / Upgraded to MyGo `v1.0.0-beta.11`**：主机、代理和转发的地址、端口使用原生键盘提示；命令面板和标签栏只滚动最近的容器。Host, proxy, and forwarding forms request alphanumeric or numeric input for addresses and ports, and the palette and tab bar scroll only the nearest container.

## [0.11.3] - 2026-12-10

### Fixed · 修复

- **只读探针命令自动放行，减少确认模式打扰 / Read-Only Probe Commands Auto-Approved**：确认模式下，风险引擎判定为纯只读探针（AST 白名单、无写重定向、无命令替换，单行 `;`/`&&`/管道复合亦可）的 `ssh_exec` 命令在非生产主机上直接放行、不再逐条弹窗，审计记为 `rule_readonly` 留痕；内部 AI 面板与外部 MCP 调用均适用。生产主机维持全确认，危险命令与普通写操作审批不变，多行/循环脚本不给只读资格仍需确认。In Confirm mode, `ssh_exec` commands classified by the risk analyzer as pure read-only probes (AST whitelist, no write redirects, no command substitution, single-line `;`/`&&`/pipe compounds included) now execute without a per-command prompt on non-production hosts, logged as `rule_readonly`; applies to both the built-in AI panel and external MCP calls. Production hosts remain fully confirmed, and dangerous/write commands are unchanged.

## [0.11.2] - 2026-12-10

### Fixed · 修复

- **MCP 打开会话审批卡片不显示、调用无限等待 / MCP Session-Open Approval Never Rendered**：外部 MCP 调用 `sessions_open` 时，审批以 `tab_id=0` 归属到键为 0 的孤儿 AI 会话，审批卡片无处渲染，客户端长时间无响应且界面上看不到任何提示。现 `aiSessionForTab(0)` 在无重定向时解析到当前活动标签的 AI 会话，审批卡片正常显示在活动标签的 AI 面板。When an external MCP client called `sessions_open`, the approval was attached to an orphan AI session keyed by 0, so the approval card never rendered anywhere and the caller waited until interrupted with no sign on screen; `aiSessionForTab(0)` now resolves to the active tab's AI session when no redirect exists.

## [0.11.1] - 2026-12-10

### Fixed · 修复

- **内置 MCP 数组结果被严格客户端整条拒绝 / Array MCP Results Rejected by Strict Clients**：`hosts_list`、`sessions_list`、`forward_list` 等返回顶层 JSON 数组的工具，此前把数组直接填入 `structuredContent`；按 MCP 规范该字段必须是 JSON 对象，部分客户端（如 OpenCode 按 record 校验）会因此整条拒绝工具结果，连文本内容也拿不到。现由内置 MCP Server 统一把数组包成 `{"items": [...]}` 再填入，文本内容保持不变，兼容按文本解析的客户端。Tools returning a top-level JSON array (`hosts_list`, `sessions_list`, `forward_list`) previously copied the array straight into `structuredContent`, which must be a JSON object per the MCP spec; strict clients (e.g. OpenCode's record validation) rejected the whole tool result, text included. The built-in MCP Server now wraps arrays as `{"items": [...]}` while leaving the text content unchanged, staying compatible with text-parsing clients.
- **带 tab_id 的 JSON 工具结果被文本前缀破坏 / Prefixed JSON Results Broke structuredContent**：显式指定 `tab_id` 调用 `host_info` 等 JSON 工具时，结果前添加的 `[tab_id=...]` 文本前缀使结果不再是合法 JSON，MCP Server 因此无法同步填充 `structuredContent`。现改为把 `tab_id`/`host_name` 注入 JSON 字段（数组包成带 `items` 的对象），纯文本工具保持原行首前缀；解码使用 `UseNumber` 避免大整数（磁盘字节数等）丢精度。Calling a JSON tool like `host_info` with an explicit `tab_id` used to prepend a `[tab_id=...]` text line, making the result invalid JSON so the MCP Server could not populate `structuredContent`; the tab context is now injected as JSON fields (arrays wrapped with `items`), text tools keep the line prefix, and decoding uses `UseNumber` to avoid float64 precision loss on large integers.

## [0.11.0] - 2026-12-10

### Added · 新增

- **内置 MCP Server 固定监听端口 / Fixed Built-in MCP Listen Port**：端口不再每次启动随机分配，默认为固定端口 `18765`（设置 → AI → MCP 集成可修改，留空恢复默认，修改后即时重启监听、重启应用仍生效），外部 MCP 客户端配置（URL + Bearer 令牌）写一次即可长期使用；端口被占用时设置页显示启动失败原因。The built-in MCP Server now listens on a fixed port by default (18765, configurable in Settings → AI → MCP Integration, applied immediately and persisted across restarts) instead of a random port per launch, so external MCP client configs stay valid across restarts; bind failures are surfaced in the settings page.

### Fixed · 修复

- **rz/sz 取消后键盘输入被吞 / Input Eaten After Cancelling rz/sz**：在文件选择框里取消上传（以及传输出错）时，此前本地一发完取消序列就结束会话、恢复键盘，远端 rz/sz 进程还没退出，紧接着输入的按键会被它当协议数据吞掉。现改为等对端流量安静（已退出）后再交还终端，期间的输出仍按序显示。Previously the local session ended as soon as the cancel sequence was sent, so keystrokes typed right after cancelling an upload were swallowed by the still-exiting remote rz/sz process; the session now ends only after the peer goes quiet, with its remaining output still shown in order.

## [0.10.0] - 2026-12-09

### Added · 新增

- **内置 MCP Server 能力补齐（分级 + 按标签寻址 + 受控建连）/ Built-in MCP Capability Tiers, Tab Addressing & Controlled Session Open**：新增三档能力档位（设置 → AI → MCP 集成）：`readonly` 只读工具集、`standard`（默认）再含执行/写入类与 `hosts_list`、`full` 再开放 `sessions_open`/`sessions_close`、`multi_host_exec` 与 `forward_create`。现有 MCP 工具新增可选 `tab_id`/`pane_id` 参数，可操作任意已打开标签（不传仍是活动标签），结果带目标标签前缀，策略/审批/审计均按目标标签判定。新增 `hosts_list`（仅目录元数据，不回密码/私钥/TOTP）、`sessions_open`（仅已保存主机，人工审批，需要补凭据或确认指纹时返回 `needs_user_action` 而非挂起，MCP 会话上限 5 个、空闲超过 30 分钟后在下次 `sessions_open`/`sessions_close` 调用时回收）与 `sessions_close`（只能关闭 MCP 自己打开的标签）。错误语义统一为稳定前缀（`tab_not_found`/`policy_disabled`/`capability_denied` 等）；同一标签的 MCP 调用串行化；审计记录补 `tabId`/`hostId`；设置页显示监听状态与最近启动错误，改端口即时重启生效；协议版本按客户端协商，JSON 结果回填 `structuredContent`，`serverInfo.version` 与应用版本对齐。Added MCP capability tiers (readonly/standard/full), optional tab_id addressing for existing tools, hosts_list/sessions_open/sessions_close with approval, per-tab serialization, richer audit fields, and protocol negotiation + structuredContent.

## [0.9.0] - 2026-12-08

### Added · 新增

- **抗量子（Post-Quantum）SSH 密钥与连接指示 / Post-Quantum SSH Keys & KEX Indicator**：密钥生成器升级为 4 算法响应式卡片网格，新增复合抗量子 **ML-DSA-44 + Ed25519**（`ssh-mldsa44-ed25519`，OpenSSH 10.6+，支持口令与注释）及纯 **ML-DSA-87**（`ssh-mldsa-87`，FIPS 204 Level 5 PKCS#8，由保险库主密码全库加密保护），并支持导入 `ML-DSA-44`/`65`/`87` PKCS#8 私钥；结合 `golang.org/x/crypto v0.60.0` 默认抗量子混合密钥交换（`mlkem768x25519-sha256`），在终端窗格状态栏展示 `PQ` 徽章与协商算法悬停详情。Added a 4-algorithm grid generator supporting composite **ML-DSA-44 + Ed25519** (`ssh-mldsa44-ed25519` with OpenSSH PEM passphrase & comment support) and NIST FIPS 204 Level 5 **ML-DSA-87** (`ssh-mldsa-87` PKCS#8 protected by the encrypted vault), external `ML-DSA-44`/`65`/`87` PKCS#8 import, and a pane header `PQ` indicator for negotiated post-quantum key exchange (`mlkem768x25519-sha256`).
- **私钥与口令的安全查看、复制与原子导出 / Master-Password Verified Private Key View, Copy & Export**：在密钥详情页支持查看与导出私钥（`0600` 权限原子落盘）和公钥（`0644`），以及查看与复制已保存口令；通过锁外 Argon2id 核验方法 `Vault.VerifyPassword` 进行主密码二次验证后方可解锁敏感材料，明文展示在 **60 秒**无操作或离开详情页时自动隐藏，复制到剪贴板的私钥/口令在 **30 秒**后自动清空（已被用户新内容覆盖时不误删）。Added master-password re-verification (`Vault.VerifyPassword`, Argon2id outside lock) to unlock private keys and saved passphrases in Key Details, with 60-second / page-leave auto-hide, 30-second overwrite-safe clipboard auto-clear, and atomic `0600` private / `0644` public key export via the native save dialog.
- **多主机并发批量公钥部署 / Concurrent Multi-Host Batch Public Key Deployment**：升级密钥管理「部署到主机」入口（并保留侧栏主机右键菜单单机部署），新增支持关键字搜索、分组胶囊筛选、全选/取消全选、「一键部署全部」、最多 4 路并发部署（复用已连接终端会话）、实时逐机状态与进度条、中途取消、失败/已取消项一键重试，以及「部署成功后将所选主机切换为使用此私钥」的原子绑定选项；遇到主机指纹或二次认证弹窗时密钥面板自动让位并保留部署进度。Added a dedicated batch deployment view with search, group filters, select-all, one-click deploy-all, up to 4 concurrent workers reusing open SSH clients, live per-host progress, cancel & retry, optional atomic host-key binding upon success, and sheet yielding for interactive trust/MFA prompts.

### Changed · 变更

- **依赖升级至 MyGo v1.0.0-beta.7 与 x/crypto v0.60.0 / Upgraded to MyGo `v1.0.0-beta.7` & `golang.org/x/crypto v0.60.0`**：在密钥卡片网格、私钥保护遮罩层及全应用布局中使用 `ui.ZStack`、CSS Grid（`s.Columns`/`s.RepeatAutoFit`）及 `style.Size`/`style.Insets` 简写，并补充 5 个 Lucide（ISC）图标。Upgraded to MyGo `v1.0.0-beta.7` and `golang.org/x/crypto v0.60.0`, adopting `ui.ZStack`, CSS Grid, `style.Size`/`style.Insets` shorthands, and 5 new Lucide icons.

### Fixed · 修复

- **解锁异步测试竞态 / Async Unlock Test Wait Predicates**：修复 `settings_test.go` 与 `hostform_test.go` 中解锁恢复断言未等待主线程 `reload()` 完成（`!unlock.busy.Peek()`）的偶发竞态，确保与主线程状态一致后再校验数据。Fixed flaky async unlock test predicates in `settings_test.go` and `hostform_test.go` by waiting for `!unlock.busy.Peek()` before reading reloaded vault state.

## [0.8.0] - 2026-12-07

### Changed · 变更

- **底层架构迁移至 MyGo 1.0（`v1.0.0-beta.4`）保留式响应式 UI / Migrated to MyGo 1.0 (`v1.0.0-beta.4`) Retained Reactive UI**：全应用界面层迁移至保留式响应式树（`Signal`/`Memo`/`Watch`/`Show`/`For`/`DynamicOn`）、自适应亮暗色彩令牌、声明式 `style`（含 `style.BreakAll`）、原生玻璃菜单（`Menu.ItemStyle`/`SeparatorStyle`）与原生 `ui/markdown` 流式渲染；50 台主机稳态重绘基准 `BenchmarkUIFrameRender` 从约 1.30 ms/op、101 KB、1,563 allocs 降至约 9.2 µs/op、0 B/op、0 allocs/op，并启用 `go tool mygo vet .` 与测试全量响应式泄漏诊断（全 0）。Migrated the full UI layer to retained reactive trees, adaptive light/dark color tokens, declarative `style` (including `style.BreakAll`), native glass menu styling (`Menu.ItemStyle`/`SeparatorStyle`), and native `ui/markdown` streaming; reduced steady-state `BenchmarkUIFrameRender` (50 hosts) from ~1.30 ms/op, 101 KB, 1,563 allocs to ~9.2 µs/op, 0 B/op, 0 allocs/op, with zero `go tool mygo vet .` warnings and zero reactive leaks.
- **全项目 UI 交互统一与无障碍增强 / Unified UI Interactions & Accessibility**：将 AI 助手的 5 个确认/审阅/审计弹窗升至顶层 `aiDialogs()` 并纳入全局快捷键屏蔽（`hasModalOpenState`）及 `Escape` 状态清理；通用浮层与滚动列表改为随视口自适应高度；侧栏、文件抽屉与 AI 抽屉统一使用 `verticalResizeHandle`（`ui.RoleSplitter`、聚焦高亮、方向键步进及双击/`Enter`/`Space` 复位）；修复快捷 AI 跨平台快捷键文案与关闭后焦点恢复、去重关闭按钮无障碍标签，并为锁屏确认补充危险按钮样式。Elevated all 5 AI modal dialogs into top-level `aiDialogs()` with global shortcut gating (`hasModalOpenState`) and `Escape` cleanup, made sheet/scroll modals viewport-responsive, unified `verticalResizeHandle` (`ui.RoleSplitter`, focus highlight, arrow-key resize, double-click/`Enter`/`Space` reset), fixed inline AI shortcut text and focus restoration, disambiguated close button labels, and marked lock confirmation destructive.

### Fixed · 修复

- **终端视图保留、分屏键控与文件目录异步导航竞态 / Terminal Preservation, Split Key & File Navigation Race Fixes**：通过扁平化窗格与标签挂载保持运行中的 `terminal.View` 在切标签和分屏时不销毁重建；修复垂直分屏分隔条重复 Key 警告、AI 后台读取设置竞态，以及后台删除/上传/保存完成后刷新旧目录覆盖在途新目录导航（`refreshRemoteDir` / `refreshLocalDir`）的问题。Preserved live `terminal.View` instances across tab switches and pane splits, eliminated vertical split-handle duplicate keys and background AI settings races, and fixed async file mutations overwriting in-flight directory navigations via `refreshRemoteDir` / `refreshLocalDir`.

## [0.7.0] - 2026-12-05

### Added · 新增

- **AI Agent 全面升级（交互、能力、生态）/ AI Agent Excellence Upgrade**：
  - 终端行内快捷 AI（`⌘⇧I` / `Ctrl+Alt+I`）、编辑器「AI 审查」与监控高负载「AI 排查」联动；审批卡片支持快捷键（`Esc` / `E` / `⌘Enter`）、拒绝补充反馈、Unified Diff 行号高亮放大审阅及文件修改一键回滚。Added terminal inline AI (`⌘⇧I`), editor/monitor integrations, approval shortcuts, Diff line-number highlights, and one-click file rollback.
  - 后台异步长任务（`exec_start` / `exec_poll` / `exec_stop`）、只读文件检索查找（`sftp_grep` / `sftp_find`）、端口转发工具（`forward_list` / `forward_create`）、多机协同金丝雀执行与 `/diff-hosts` 对比、主机级 AI 访问策略（只读 / 禁用 / 仅本地模型）与运维备注、多模态图片附件、自定义斜杠剧本、模型「对话 / 流式 / 工具」三项能力探测与纯聊天降级。Added background jobs, SFTP grep/find, port-forward tools, multi-host canary & `/diff-hosts`, per-host AI policies & notes, multimodal image attachments, custom playbooks, and 3-part capability probing with chat-only fallback.
  - 操作审计日志弹窗（可选 `0600` 权限写入 `ai-audit.jsonl`）与纯 Go `127.0.0.1` 双向 MCP Server/Client（外部写/执行调用强制降级走原生确认卡片）。Added AI audit log modal (optional `0600` `ai-audit.jsonl`) and loopback bidirectional MCP Server/Client with native approval gating.

### Security · 安全

- **生产排障安全边界（P0）/ Production Safety Boundaries**：固定分屏窗格 `paneID` 与 `⌘E` 同窗格来源绑定、唯一出站关口统一脱敏与外发预览、运行中实时权限同步 / 审批编辑命令 AST 重检 / 人工接管终端、跨服务商切换自动隔离旧会话历史、最小主机上下文开关以及断连写操作「结果未知」隔离重试。Added pinned split-pane targeting, unified outbound redaction + preview, live permission sync & edited-command re-check, human takeover, cross-provider history isolation, minimal topology mode, and unknown-outcome disconnect protection.
- **四层防 OOM 与只读资源炸弹护栏 / 4-Layer OOM & Resource-Bomb Guardrails**：远端 `ssh_exec` 自动包裹 `timeout -k 3`、`ionice -c 3`、`nice -n 19` 及经典文本扫描工具 `ulimit -v` 内存上限；`ExecContextStream` 输出洪水主动早停；无边界 `grep -r`/`cat *.log`/`find /`/`journalctl`/`docker logs`/`redis-cli KEYS`/`lsof`/`du`/`sort` 软拦截并引导 AI 自我改写；`strace`/`gdb`/`jmap`/`jstack -F`/无 `-c` `tcpdump` 标为高危；高内存/高磁盘监控动态刹车确认。Added remote sandbox (`timeout`/`ionice`/`nice`/`ulimit -v`), SSH flood early-stop, soft-guard LLM self-correction, STW debugger blocking, and high-load dynamic brake.

### Changed · 变更

- **核心引擎解耦与成熟库替换 / Core Engine Decoupling & Library Refactor**：将服务器监控、会话日志与主机信任下沉至 `core/engine`；用 `mvdan.cc/sh/v3`、Goldmark、go-diff 等宽松协议库替换 Shell AST / Markdown / Diff / 串口手写实现，并补齐基准与模糊测试。Moved monitor/log/known-hosts to `core/engine` and adopted `mvdan.cc/sh/v3`, Goldmark, and `go-diff` with fuzz & benchmark coverage.

## [0.6.12] - 2026-12-02

### Added · 新增

- **应用内签名自更新与增量更新 / Signed In-App Auto-Updates & Delta Patches**：接入 MyGo 内置 `mygo.Updater`（Ed25519 签名校验 + bsdiff 增量补丁），发现新版本时可直接在应用内点击「立即更新」下载并展示进度条，支持取消下载、后台下载与一键重启切换（从 `0.6.12` 起支持跨版本应用内增量更新）；在开发环境或包管理器安装路径下自动回退至 Homebrew / GitHub Releases 指引。Integrated MyGo's signed `mygo.Updater` with bsdiff delta patches, progress bar, cancel/retry, one-click relaunch, and automatic fallback when self-update is unavailable.

### Changed · 变更

- **安全与依赖更新 / Security & Dependency Updates**：升级 `github.com/pkg/sftp` 至 `v1.13.13`（包含并发竞态安全修复 `GHSA-2cq8-f6vp-3rjq` 与 `NewClient` 会话泄漏修复），升级 `golang.org/x/net` 至 `v0.63.0`。Updated `github.com/pkg/sftp` to `v1.13.13` (security fix `GHSA-2cq8-f6vp-3rjq` and session leak fix) and `golang.org/x/net` to `v0.63.0`.

### Fixed · 修复

- **Windows CI 单测兼容 / Windows CI Test Compatibility**：修复 `core/sshconn` 在 Windows 下的 SFTP 绝对路径重复拼接与 PTY 用例跳过检查，全平台 CI 检查恢复通过。Fixed Windows path and PTY skip handling in `core/sshconn` tests.

## [0.6.11] - 2026-12-02

### Added · 新增

- **内置编辑器自动换行开关 / Built-in Editor Word-Wrap Toggle**：内置 UTF-8 文本编辑器底栏新增「自动换行」开关，关闭后长行不折行并支持横向滚动，偏好自动保存在本机。Added a word-wrap toggle in the built-in UTF-8 editor for horizontal scrolling of long lines, persisted locally in `device.json`.

### Changed · 变更

- **底层框架升级至 MyGo v0.11.1 / Upgraded to MyGo v0.11.1**：提升浮层与菜单的焦点及悬停稳定性、macOS 长段落排版速度与终端渲染效率；支持 Windows 下自动发现 `~/.config/ghostty/themes` 主题及剪贴板 LF 换行规范化；打包版发生异常退出时自动写入 `crash.log`，并降低 GPU 与字体内存占用。Improved overlay focus/hover stability, macOS long-paragraph layout speed, VT rendering, Windows Ghostty theme discovery and LF clipboard normalization, automatic packaged `crash.log`, and GPU/font memory usage.
- **高危确认弹窗标红防护 / Destructive Confirmation Safety**：全应用 14 处删除、覆盖及高危命令确认弹窗中的危险操作按钮统一改为红色警示样式，同时保持“取消”为回车默认焦点。Styled destructive actions in red across all 14 confirmation dialogs while keeping Cancel as the default Enter target.
- **分屏尺寸约束与截断提示优化 / Split Limits, Reset & Truncation Tooltips**：双栏文件抽屉新增每栏最小宽度限制（120 DIP），终端分屏分隔条支持双击复位为 50/50；长标题、标签和路径文本仅在实际发生省略截断时显示完整提示。Added 120 DIP minimum pane limits to the dual-pane file drawer, double-click 50/50 reset to terminal splits, and truncation-aware tooltips on ellipsized labels.

### Fixed · 修复

- **真实更新日志展示 / Release Notes & In-App Update Changelog**：发版流程改为从 `CHANGELOG.md` 提取真实更新日志置于下载表格之前，客户端「发现新版本」弹窗自动过滤下载表格，只展示实际变更内容。Extracted real changelogs from `CHANGELOG.md` for GitHub Releases and filtered out the Downloads table in the in-app update dialog.

## [0.6.10] - 2026-11-30

### Fixed

- **UI Hang on Auto-Reconnect & Timeout Protection (`app.go`, `core/sshconn/shell.go`)**: Moved `OpenShell` out of `finishReconnect` on the UI main thread into the background `retryReconnect` goroutine so a stalled SSH `shell` request can no longer freeze the entire application; added `OpenShellContext` with a 15-second timeout and cancellation cleanup across connect, split, and reconnect flows, moved remaining synchronous `Close()` calls off the main thread, and captured `client` safely before background `ensureFiles` calls.

## [0.6.9] - 2026-11-28

### Added

- **AI Agent Tooling, Safety & Structured Plan (`core/ai/`, `aiagent.go`, `aipanel.go`, `core/sshconn/`)**: Added native Anthropic `/v1/messages` protocol with prompt caching, `sftp_write` and `sftp_edit` with Unified Diff approval cards, `tool_output_read` paging for large outputs, concurrent read-only tool execution, automatic context compaction and secret redaction, lexical dangerous-command guards, structured `update_plan` progress bar, and optional sharded encrypted AI conversation sync (`aichat.vault.json`).
- **Live Execution Feedback & MyGo Plugins (`aipanel.go`, `view.go`, `dualpane.go`, `sheets.go`, `settings.go`, `hostform.go`)**: Integrated MyGo's `plugins/loading` (`BouncingDots`, `Orbit`, `Arc`, `Pulse`, `Radar`) and `plugins/glass` (`ScrollEdge`, `Glass{Interactive: true}`) for live AI Agent phase/elapsed feedback, tool execution indicators, code block header bars, floating scroll-to-bottom pill, and unified async busy indicators across the app.

### Changed

- **Idle CPU & Render Optimization (`view.go`, `design/motion.go`, `design/coat.go`, `aipanel.go`, `hostactions.go`)**: Removed the infinite `ReachableBreathe` animation loop that forced idle 120 FPS full-window redraws, added bounded caches for `design.NewCoat` and AI Markdown parsing, and cleared stale `probeChecking` states on re-probe.

### Fixed

- **Scrollable Approval Card, Timeouts & Localized Errors (`aipanel.go`, `monitor.go`, `app.go`, `editor.go`, `sync.go`, `hostactions.go`)**: Made long AI approval command previews scrollable without pushing action buttons off-screen, fixed duplicated live tool output in headers, added 5s/15s timeouts and cancellation to SSH monitor, distro probe, and remote editor reads, decoupled AI shard sync failures from main vault reload, and replaced remaining raw English SSH/probe errors with actionable Chinese messages.

## [0.6.8] - 2026-11-27

### Added

- **Encrypted AI Agent Conversation History Persistence (`aipanel.go`, `library.go`, `app.go`, `settings.go`, `main.go`, `docs/storage.md`)**: Persisted AI Agent conversations inside the encrypted vault (`kindAIChat` / `aichat`) scoped per host/local/global target so history, tool-call summaries, and compressed context survive tab close, app restart, lock/unlock, sync, and backup import/restore, with a "最近会话" quick-resume list on the welcome view and graceful flush on window close.

### Fixed

- **AI Agent Timeout Redesign & Approval Cancellation (`aipanel.go`, `aiagent.go`, `core/ai/agent.go`, `app.go`)**: Removed the fixed 3-minute whole-turn timeout that caused multi-step troubleshooting and human approval waits to be misreported as "无法连接到 AI 服务", replacing it with per-request response-header (90s / 5m local) and stream-idle (120s) timeouts, mapping `context.DeadlineExceeded` to `ai.ErrTimeout`, resetting `toolWaitingApproval` status on cancel/stop, and distinguishing timeout, stream interruption, invalid response, TLS, DNS, and connection-refused errors in `friendlyAIError`.
- **Cross-Provider Protocol Compatibility (`core/ai/client.go`, `core/ai/agent.go`, `core/ai/agent_test.go`, `core/ai/client_test.go`)**: Preserved Google Gemini `extra_content.google.thought_signature` and OpenRouter `reasoning_details` across multi-turn tool calls, added cross-provider message sanitization (`skip_thought_signature_validator` fallback when switching to Gemini, stripping `reasoning_content`/`reasoning_details`/`extra_content` where unsupported, removing non-standard `tool.name`, and normalizing unsafe/overlong `tool_call_id` pairs), parsed Google JSON-array error payloads, separated display `<think>` text from wire `reasoning_content`, tightened `/responses` fallback, hardened SSE tool-call merging and trailing-EOF tolerance, added pre-output transport retries on stale connections, added `IsDangerousExecCommand` for safe multiline `ssh_exec` probes, and sanitized NUL/UTF-8 boundaries in `formatExecResult`.

## [0.6.7] - 2026-11-26

### Fixed

- **Windows Portable Build Missing `ghostty-vt.dll` (`.github/workflows/release.yml`, `.github/release-notes.md`, `app.go`, `locales/`, `terminal_error_test.go`)**: Packaged all entries from `.mygo-files` (including `ghostty-vt.dll`) into the Windows portable zip with post-archive verification, added portable extraction guidance in release notes, and replaced raw missing-library errors with localized actionable guidance.

## [0.6.6] - 2026-11-25

### Fixed

- **Startup Crash on Fast Session Restore (`main.go`, `app.go`, `main_test.go`)**: Moved `restoreSession()` into `mygo.App.WhenReady` after `a.post = win.Update` is initialized, and guarded `restoreSession()` against `a.post == nil`, preventing a `nil` pointer panic in `connectWithLayout` when saved hosts connect before the window finishes initializing.

## [0.6.5] - 2026-11-25

### Fixed

- **Terminal Drag-and-Drop Upload Directory & User Ownership (`files.go`, `folderupload.go`, `promptstate.go`, `core/sshconn/sftp.go`, `app.go`)**: Resolved drop-upload targets via `paneUserAndDir` (supporting OSC 0 and prompt-tracked paths without downgrading full paths to basenames), resolved the switched user's remote `(Home, UID, GID)` after `su`/`sudo` so `~` expands to the active terminal user's home, preserved existing file permissions on overwrite, and applied `Chown` to uploaded files and newly created directories when permitted.

### Changed

- **Non-Intrusive Floating Transfer Queue (`view.go`, `files.go`, `app.go`)**: Terminal drag-and-drop uploads no longer auto-open the SFTP drawer; instead, a compact floating transfer queue appears at the bottom-right of the terminal and automatically dismisses after all transfers succeed (staying visible on errors/cancellations for retry).

## [0.6.4] - 2026-11-19

### Changed

- **Consolidated About & Updates Tab in Settings (`about.go`, `settings.go`, `update.go`, `view.go`, `palette.go`, `main.go`)**: Moved About & Updates into a dedicated "关于" tab in Settings (displaying author attribution, GitHub repository link, MIT License, MyGo engine version, and update checks), removed the redundant sidebar footer icon and General-tab section, and restored the native macOS menu bar About dialog.

## [0.6.3] - 2026-11-19

### Added

- **Cross-Platform About Sheet (`about.go`, `about_test.go`, `view.go`, `palette.go`, `update.go`, `main.go`)**: Added a unified "关于 Serval" sheet across macOS, Windows, and Linux displaying author attribution (`jhzhang09`), GitHub repository link, MIT License, dynamic MyGo engine version, and integrated update check, accessible from the sidebar footer, Command Palette, Settings, and macOS app menu.

## [0.6.2] - 2026-11-19

### Fixed

- **Terminal Prompt Duplication on Resize (`app.go`, `sessionlog_test.go`)**: Enabled MyGo `ShellIntegration: true` on terminal creation so local `zsh` automatically injects OSC 133 prompt markers and remote shells emitting OSC 133 clear the old prompt at the previous width before reflowing, preventing duplicate prompt ghosts when repeatedly toggling the AI Agent drawer or file drawer.
- **AI Slash & Mention Popup Alignment (`aipanel.go`, `aipanel_test.go`)**: Left-aligned rows in the `/` slash command and `@` context mention popups with full-width ellipsis truncation.

### Docs

- **Light-Mode README Screenshots (`docs/screenshots/`)**: Refreshed `welcome.png`, `workspace.png`, and `ai-agent.png` in light mode for `README.md` and `README.zh-CN.md`.

## [0.6.1] - 2026-11-19

### Added

- **AI Agent Multi-Line Composer, Rich Inline Markdown & Tail Log Reading (`aipanel.go`, `aiagent.go`, `core/sshconn/sftp.go`)**: Upgraded the AI input box to a multi-line auto-sizing `ui.TextArea` (`Enter` sends, `Shift+Enter` inserts newline), added keyboard navigation (`Up`/`Down`/`Tab`/`Enter`/`Esc`) for `@` and `/` popups, `@SFTP目录` context attachment, `ui.RichText` inline bold/code rendering, shell-only terminal insert buttons, answer copy, user message edit-and-resend, history conversation inline rename, and `sftp_read(tail=true)` (`Files.ReadTailLimited`) for large remote/local logs.
- **Hardened AI Safety & Persistent Drawer Preferences (`core/ai/client.go`, `aiagent.go`, `settings.go`, `library.go`, `view.go`)**: Hardened `IsDangerousCommand` against path prefixes, command wrappers, command substitutions, and destructive network/process commands; added `IsReadOnlyProbeCommand` so `aiModeAuto` on production hosts allows read-only probes while requiring confirmation for mutating commands; added Telnet/Serial protocol guards, live session snapshot refresh, SFTP relative path resolution, context history compression, and local persistence for `AIWidth`, `FilesWidth`, and `AIMode`.

### Fixed

- **UI Layout, Modal Ordering, Broadcast/Transfer & AI Concurrency (`aipanel.go`, `view.go`, `app.go`, `hostform.go`, `palette.go`, `settings.go`)**: Fixed form scroll clipping, active tab/split-pane highlight clarity, single-line ellipsis truncation, modal occlusion and background wakeup handling, `startAgentRun` step-map data race, empty-state (`tabID == 0`) AI session migration on first tab open, in-place retry for failed turns, and updated AI Agent i18n catalogs (`locales/`).

## [0.6.0] - 2026-11-18

### Added

- **Dual-Pane SFTP Polish & Built-In Local/Remote Text Editor (`core/sshconn/sftp.go`, `dualpane.go`, `files.go`, `editor.go`, `sheets.go`)**: Added local/remote empty-file creation with conflict detection (`ErrRemoteExists`), symlink-safe recursive directory deletion (`Files.RemoveAll` and `removeLocalPath`), download overwrite confirmation, symmetric filter/hide-dotfiles/sort subbars, local directory quick-jump presets, remote path pinning (`filesPinned`), `"Open in Terminal"` navigation, double-click regular file editing in both panes, local file text editing with mtime/hash conflict detection and atomic writes, and an editor status bar (`lines · bytes · UTF-8 · EOL`).
- **Host Form Test Connection & Auto-Auth Password (`hostform.go`, `app.go`)**: Added optional password entry for `Auto` authentication and a `"Test Connection"` probe action (`testHostConnection`) that validates jump hosts, proxies, and host keys before cleaning up the test session.
- **Navigation Shortcuts, Monitor Bars & Sidebar Clarity (`view.go`, `app.go`, `palette.go`, `hostorder.go`)**: Added `⌘N` (New Host), `⌘T` (New Local Terminal), `⌘1`–`⌘9` (switch tabs), and `⌘⌥←`/`→` (step split-pane focus, also exposed in Command Palette); displayed `#tag` chips (up to 3 + `+N`) on host rows, live indicator dots & host counts on collapsed groups, clickable active tunnel badges (`paneTunnels`) on pane headers, and 3px `ui.Progress` resource bars in the Server Monitor strip.
- **Snippet Variable Defaults & Encrypted Vault Backup/Restore (`snippet.go`, `settings.go`, `dialogs.go`)**: Added `{{var:default}}` placeholder prefill and search filtering in the Snippets panel, plus encrypted vault backup export and backup restore/merge (supporting same-vault HLC merge, cross-vault password-unlocked merge, and empty-vault adoption) in Settings.

### Fixed

- **Nested Row Buttons & Missing Palette Arrow Icons (`dualpane.go`, `design/icons/`)**: Refactored file/bookmark rows into side-by-side non-nested buttons for accessibility and automation, and added missing Lucide `arrow-left` and `arrow-right` SVG icons alongside `file-plus`, `radar`, `arrow-up-down`, `pin`, and `pin-off`.

## [0.5.2] - 2026-11-18

### Changed

- **MyGo v0.10.0 Upgrade & UI Lifecycle Migration (`go.mod`, `*.go`)**: Upgraded `github.com/egoist/mygo` from `0.9.0` to `0.10.0`, migrated UI keys to `Context.Key`, replaced per-frame focus polling (`focusSearch`/`focusTerm`) with persistent `ui.Handle` bindings (`searchHandle`/`termHandle` with `SelectAll` on find reopen), and updated UI scroll tests for tighter scroll clipping.
- **Glass Popover & Context Menus (`sheets.go`, `view.go`, `dualpane.go`, `aipanel.go`, `keyspanel.go`, `proxypanel.go`, `snippet.go`, `settings.go`)**: Styled all in-window context menus and dropdown menus with `glass.Glass` panels, card borders, and concentric corners matching modal sheets.
- **Start-Truncated Path Ellipsis (`view.go`, `dualpane.go`, `editor.go`, `settings.go`)**: Added `.TruncateStart()` to pane header paths, dual-pane SFTP titles, remote editor subtitles, session log directories, and local sync folder paths so trailing directory/file names remain visible when space is tight.
- **Cleaner Terminal Exit & Leaner Windows Builds (`app.go`, `.github/workflows/`)**: Enabled `terminal.Options.NoExitMessage` so ended sessions use Serval's header chip and reconnect banner without injecting `[Process exited]` into the terminal screen, and added `-tags=mygo_nowebview` to Windows CI and release builds to omit unused WebView2 loader code.

## [0.5.1] - 2026-11-17

### Fixed

- **Windows / Linux Titlebar Caption Inset (`view.go`, `tab_test.go`)**: Reserved `c.TitleBar().Right` padding in the top tab bar so native window minimize/maximize/close controls no longer overlap or intercept clicks on the Find, SFTP Files, and AI Agent buttons.
- **Sidebar Command Shortcut Wrapping on Windows (`view.go`, `editor.go`, `design/icons/command.svg`)**: Replaced the fixed-width multi-line `Ctrl+Shift+K` badge inside the sidebar filter input with a compact command icon on non-macOS platforms (keeping the full shortcut in its tooltip), and prevented wrapping on the editor save hint and welcome shortcut row.

## [0.5.0] - 2026-11-17

### Added

- **Enter-to-Reconnect on Ended Terminals (`app.go`, `locales/`)**: Pressing `Enter` inside a focused disconnected terminal pane immediately triggers reconnection cleanly without interfering with find bars, dialogs, or active auto-reconnects, and canceling auto-reconnect restores terminal focus.
- **Guided Sync & Restore Onboarding (`sync.go`, `settings.go`, `design/icons/external-link.svg`)**: Upgraded both Settings → Sync and the empty-device **Restore Vault** dialog with WebDAV/S3 vendor presets, beginner-friendly step-by-step guides, vendor-native credential terminology hints (`SecretId`/`SecretKey`, `AK`/`SK`), automatic `Region` inference from Endpoints, one-click console links, and automatic subdirectory fallback (`serval/vault.json` ↔ root `vault.json`).

### Changed

- **Cloud S3 Protocol Compatibility (`core/syncer/s3.go`)**: Automatically selects Virtual-Hosted-Style for AWS S3 (with regional `s3.<region>.amazonaws.com` endpoints), Aliyun OSS, Tencent COS, and Huawei OBS while keeping Path-Style for Cloudflare R2 and MinIO, and classifies S3 XML errors (`NoSuchBucket`, `SignatureDoesNotMatch`, `AccessDenied`, `PermanentRedirect`) for accurate troubleshooting.
- **Dependency Updates**: Upgraded `github.com/egoist/mygo` to `0.9.0`, `golang.org/x/crypto` to `0.59.0`, `github.com/klauspost/compress` to `1.18.7`, and `github.com/cloudflare/circl` to `1.6.3`.

## [0.4.0] - 2026-11-17

### Added

- **Google Gemini & MiniMax AI Providers (`settings.go`, `core/ai/client.go`)**: Added official Google Gemini (OpenAI-compatible endpoint with `imagen`/`veo`/`lyria` filtering) and MiniMax (`MiniMax-M2.7` / `MiniMax-M2.5` presets) providers, plus priority-ranked `/models` discovery and structured API error messages.
- **Per-Terminal AI Conversation History (`aipanel.go`, `design/icons/history.svg`)**: Each terminal tab now maintains its own independent AI conversation history list (`历史会话`), one-click `新开会话` (`/new`), conversation switching, and per-conversation deletion without cross-tab leakage.

### Changed

- **Per-Tab AI & SFTP Drawer Isolation (`app.go`, `aipanel.go`, `aiagent.go`, `files.go`)**: Isolated AI Agent drawer visibility (`open`), active streaming turns, and SFTP file drawer state strictly per terminal tab so opening, closing, or switching tabs never mutates other tabs or inherits old drawers onto newly opened terminals.
- **Unified Workspace Chrome & Entry Points (`view.go`)**: Consolidated duplicate AI and split-pane controls into clean architectural layers—sidebar footer strictly for global vault resources and settings, top tab toolbar strictly for tab tools (`查找 ⌘F`, `文件 ⌘J`, and the single `AI Agent ⌘I` drawer toggle), and per-pane headers/`••• 窗格操作` menus for pane splitting and connection controls.

### Fixed

- **Intentional AI Triggering (`hostactions.go`, `aipanel.go`)**: Opening the AI drawer from the UI or switching tabs never automatically dispatches terminal error analysis; one-click error analysis remains explicitly triggered via `⌘E` / Command Palette.
- **Update Dialog Changelog & Windows Test Stability (`update.go`, `core/sshconn`)**: Enabled full Markdown rendering for GitHub Release notes in the update dialog and resolved Windows loopback probe/port-forward test races.

## [0.3.0] - 2026-11-16

### Added

- **Multi-Provider AI Management & Model Auto-Fetching (`settings.go`, `aipanel.go`, `core/ai`)**: Replaced fixed provider presets with full multi-provider management (`+ 添加提供商`) supporting OpenAI, DeepSeek, Qwen, Kimi, Ollama, and custom OpenAI-compatible endpoints, isolated per-provider keychain API keys, edit/delete actions, and automatic `/models` endpoint fetching with a model picker.
- **Multi-Tab Opening on Double-Click (`hostactions.go`)**: Double-clicking an already-connected host in the sidebar now launches an additional tab (`name (2)`, `name (3)`) instead of only focusing the existing tab.
- **Updated Documentation & Screenshots (`README.md`, `README.zh-CN.md`, `docs/screenshots/`)**: Refreshed hero workspace screenshot and added Welcome/Host Sidebar and Split Terminal/AI Agent previews.

### Changed

- **Host Connectivity & Active-Session Indicators (`core/sshconn/probe.go`, `design/coat.go`, `hostactions.go`, `view.go`)**: Upgraded SSH probing to validate the RFC 4253 `SSH-` banner and tunnel through SOCKS5/HTTP proxies (eliminating Surge/TUN local TCP false positives), separated connectivity state onto host icons (subtle breathing when reachable, muted gray when unreachable) from the right-side green dot reserved strictly for open sessions, and cleared stale probe results when editing a host.

### Fixed

- **macOS Keychain Prompt Caching (`app.go`, `settings.go`, `sync.go`)**: Cached OS keychain reads in memory per session (`isRememberedOnDevice`, `syncPassword`) and persisted `aiKeyMigrated` in `device.json` to prevent repeated macOS Keychain prompts during startup and vault operations.
- **Pane Header Button Shift on Disconnect (`library.go`)**: Fixed the transient `cols × rows` badge disappearance causing `"重新连接"` / `"取消"` action buttons to shift mid-click.

## [0.2.0] - 2026-11-14

### Added

- **S3-Compatible Cloud Sync (`core/syncer/s3.go`)**: Added pure-Go AWS SigV4 sync support for Amazon S3, Cloudflare R2, MinIO, Alibaba OSS, Tencent COS, and Huawei OBS (`s3://bucket/vault.json`), with ETag optimistic locking, unified conflict overwrite option, and unified Settings Sync tab with draft auto-save and one-click **Sync Now**.
- **Telnet & Cross-Platform Serial Transports (`core/telnet`, `core/serial`)**: Added Telnet and cross-platform Serial port connections (including Windows Win32 Overlapped I/O and registry COM port enumeration, macOS, and Linux) with terminal isolation and protocol-specific controls.
- **Docked AI Agent & Quick Error Analysis (`core/ai`, `aiagent.go`, `aipanel.go`)**: Added a resizable right-hand AI Agent drawer (`⌘I` / `Ctrl+Shift+I`) and one-click terminal pane error analysis (`⌘E` / `Ctrl+Shift+E`), supporting OpenAI SSE streaming, collapsible thinking/tool cards, GFM Markdown tables, multi-profile provider switching (DeepSeek, OpenAI, Qwen, Kimi, Ollama, and custom OpenAI-compatible endpoints), `@` context mentions, `/` slash commands, and 3 permission levels (Auto with dangerous-command guard, Confirm, Observer) backed by encrypted keychain API keys.
- **In-App Update Checker (`update.go`)**: Added asynchronous GitHub Releases version checking, startup auto-check toggle, release notes sheet, and one-click Homebrew upgrade command copy / GitHub download link.
- **Lightweight SSH Server Monitor (`monitor.go`)**: Added a server health status bar displaying CPU load, memory, and disk usage for active SSH sessions.
- **OS / Distro Auto-Detection (`core/hosts/distro.go`)**: Automatically detects remote OS/distributions and displays crisp distro icons alongside deterministic host coats.
- **Host Drag-and-Drop Reordering & Persistent Custom Groups (`hostorder.go`)**: Added sidebar drag-and-drop host reordering within groups and across groups, plus persistent empty custom groups.
- **SSH Workflow & 23-Item UI/UX Polish**: Added one-click `ssh-copy-id` public-key deployment, async TCP/RTT latency probing, multi-tag (`#tag`) filtering, logon scripts, `user@host[:port]` paste parsing, terminal copy-on-select & right-click behavior options, SFTP directory bookmarks & editable path bars, resizable sidebar, dedicated **Security** settings tab, global password/secret reveal toggles, scrollable tab bar with `+` Local Shell button and connection pills, `broadcastBar` with `#1..N` pane chips, sidebar Snippets entry with one-click run, local pane context operations in the dual-pane SFTP drawer, and queue retry/remove/clear-completed controls.

### Fixed

- **WebDAV Resilience & Proxy Compatibility**: Enforced HTTP/1.1 with transient 502/504/connection-reset retries, multi-layer transparent Gzip decompression, `PROPFIND` metadata probing, strong ETag normalization, automatic `MKCOL` parent directory creation, and stale temp cleanup.
- **Cross-Platform & UI Stability**: Fixed Windows CI `TestExecContext` failure without `/bin/sh` (`TestExecContextCrossPlatform`), Windows backslash path shortening and loopback RTT/port checks, `ssh-keygen` comment preservation on OpenSSH private-key import, `@`/`/` AI quick menu layout alignment, narrow-window mutual exclusion between SFTP and AI drawers, and zero-tab `⌘W` window-close protection.

## [0.1.0] - 2026-11-09

### Features
- **原生 GPU 渲染工作台**：基于 Go 与 [MyGo](https://github.com/egoist/mygo) 构建，无 WebView / Electron 依赖，支持浅色、深色与跟随系统主题，以及简体中文与英文双语界面。
- **端到端加密保险库（`core/vault`）**：采用 Argon2id 派生主密码与 XChaCha20-Poly1305 按记录加密存储主机、私钥、密码、口令、TOTP 密钥、代理、端口转发与代码片段；支持系统钥匙串自动解锁、闲置自动锁定、混合逻辑时钟（HLC）按记录合并、WebDAV 云同步与本地同步文件夹。
- **SSH 连接、多级跳板机与代理**：支持密码、Ed25519 / RSA 私钥、ssh-agent、keyboard-interactive 多步验证与 RFC 6238 TOTP 自动填写；支持最多 8 级跳板机链路、SOCKS5 / HTTP 代理、ssh-agent 转发、断线指数退避自动重连与上次会话布局恢复。
- **端口转发管理**：支持本地转发（Local）、远程转发（Remote）与动态转发（SOCKS5），可绑定主机随连接自动启停并实时查看流量统计。
- **多标签、分屏终端与本机 Shell**：支持水平／垂直任意比例分屏、终端内查找（`⌘F`）、多窗格广播输入（生产环境独立红框警示）、带 `{{变量}}` 占位符的代码片段与纯文本远程会话日志。
- **双栏可调 SFTP 文件抽屉与 ZMODEM（`rz` / `sz`）**：左右并排显示本机与远程目录路径，支持拖动调整抽屉宽度与左右分栏比例；支持文件与递归文件夹双向拖拽上传／下载、访达拖入上传、拖出到桌面、传输队列进度与取消、新建文件夹／重命名／改权限／删除、远端 UTF-8 文本在线编辑（带外部修改冲突检测），以及纯 Go 原生 ZMODEM（`rz` / `sz`）传输。
