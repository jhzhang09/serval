# 开发计划

目标：功能对齐 Netcatty 的核心用法，在轻量、好看、易用、数据可同步上做得更好。本文按里程碑排列任务，每个任务写明范围、涉及文件、验收标准和依赖，可以单独交给一个 agent 完成。

领任务前先读 [AGENTS.md](../AGENTS.md) 和 [architecture.md](architecture.md)。

## 怎么用这份计划

- **任务编号**：字母表示领域（F 基础、C 连接、T 终端、S 同步、P 文件、N 网络、R 发布、M 移动端），数字表示顺序。分支名用编号，例如 `feat/S1-webdav`。
- **规模**：S（半天以内）、M（一到两天）、L（三天以上，建议先拆分或先交设计稿）。
- **依赖**：列出的任务完成并合并后才能开始。
- **需决策**：标了“需决策”的事项，由项目所有者拍板后才能实现；agent 可以先提交备选方案，但不要自己定。
- **完成**：满足“验收标准”的每一条，并通过 [review-checklist](review-checklist.md)。完成后在本文把状态改成“已完成”，写上分支名。
- **范围外的发现**：做任务时发现的其他问题，记到本文末尾“待整理”，不要顺手修。
- **状态标记**：“已完成”表示验收通过并已合并到 main；“修改中”“返工”表示验收未通过，修改要求见对应的验收报告（[docs/reviews](reviews)），在原分支上继续提交。

## 当前进度（2026-11-09 第二批合并后）

第一批 14 项（F1–F6、C1、C2、C4、C5、T1、T2、P1、P2）与第二批（F7、C3、C6、T3–T6、N1、N2、P3–P5、S1–S3、S5、R5）均已合并到 main。

## 已完成（0.1.0）

| 领域 | 功能 |
|---|---|
| 终端 | 多标签、窗格左右上下拆分、窗格卡片显示主机/目录/延迟/尺寸、保活与卡顿提示、会话结束后一键重连 |
| 连接 | 密码、私钥、ssh-agent 认证；主机密钥校验（未知确认、变化拒绝）；多级跳板机；SOCKS5/HTTP 代理；逐跳询问密码 |
| 数据 | 加密保险库；主密码（第一次保存秘密时设置）；锁定页面；在这台设备上记住；记住密码（连接成功后才保存） |
| 同步基础 | 混合逻辑时钟、删除墓碑与清理水位、`Vault.Merge`、保留未知字段、主机信任记录进保险库 |
| 主机 | 添加、编辑、复制、删除、分组、认证方式、生产环境标记、右键菜单、重置主机密钥 |
| 密钥 | 导入（文件或粘贴）、生成 Ed25519/RSA 4096、复制公钥、重命名、删除、口令保存 |
| 文件 | SFTP 目录浏览（只读），跟随终端当前目录 |
| 其他 | 命令面板（⌘K）、冷调玻璃风格、浅色/深色、动效规范、减少动效与减少透明度适配、macOS 打包 |

明确不做：读取 `~/.ssh/config`、从其他工具（MobaXterm、SecureCRT 等）导入、终端关键词高亮（T5）。

## 里程碑

| 里程碑 | 目标 | 包含任务 |
|---|---|---|
| **里程碑 1：日常可用** | 单台 Mac 上可以替代 Netcatty 的日常 SSH 使用 | F1 F2 F3 F4 F5 F6 C1 C2 C4 C5 T1 T2 P1 P2 |
| **里程碑 2：多设备** | Windows、macOS、Linux 之间同步数据 | S1 S2 S3 R1 R2 F7 |
| **里程碑 3：效率** | 高频操作更快 | T3 T4 T6 C3 N1 P3 P4 |
| **里程碑 4：发布** | 可以公开给别人用 | R3 R4 R5 R6 S4 S5 |
| **里程碑 5：扩展** | 移动端与其他协议 | M1 C6 C7 P5 以及“需决策”中被采纳的项目 |

## 可以并行的任务

`app.go`、`view.go` 是多数任务都会改的热点文件，同时进行的任务尽量避免都大改它们。下面几组互不冲突，可以分给不同 agent 同时做：

- 一组：S1（主要在 `core/` 和新文件 `sync.go`）
- 二组：P1、P2（文件抽屉，`view.go` 的 `filesDrawer` 和新文件 `files.go`）
- 三组：F3、F4（`library.go`、`sheets.go`）
- 四组：R1、R2（只改构建和平台差异代码）

---

## F 基础

### F1 正式的应用标识符（S，已完成：`feat/F1-app-identifier`）

- **背景**：确定正式的应用标识符为 `io.github.jhzhang09.serval`，和仓库 `github.com/jhzhang09/serval` 对应。系统安全存储（macOS 钥匙串、Windows 凭据管理器、Linux Secret Service）按它区分应用，隔离本应用的数据。
- **变更记录**：2026-11-08 由 `io.github.serval-app.serval` 改为现值（仓库建在个人账号下，没有 `serval-app` 组织）。保险库在配置目录 `Serval` 下，不受影响；旧标识符下“在这台设备上记住”的钥匙找不到了，第一次启动新版本要输入一次主密码，勾选“记住”后写入新条目。以后不要再改：每改一次，所有用户都要重新输入主密码。
- **范围**：改 `mygo.json`；README 的打包说明。
- **验收**：打包后 `codesign -dv` 显示新标识符；“记住”失效后能用主密码解锁，并重新记住。

### F2 设置存储（M，已完成：`feat/F2-settings`）

- **背景**：外观（浅色/深色）现在只在内存里，重启就丢；终端设置（T1）、同步设置（S2）都需要地方存。
- **范围**：
  - 区分两类设置：**随同步**的（外观、终端字体与主题、代码片段默认值）存进保险库，记录类型 `settings`，固定 ID；**只属于本机**的（窗口位置已由 MyGo 管理、同步账号的本机令牌、最近使用）存配置目录下的 `device.json`，不进保险库。
  - `library.go` 增加读写接口；设置面板入口放在命令面板和侧栏。
- **涉及**：新文件 `settings.go`；`app.go`（`appearance` 字段改为读设置）；`palette.go`。
- **验收**：切换外观后重启仍然生效；两份保险库 `Merge` 后设置按版本号取较新者（单元测试）；本机设置不出现在 `vault.json` 里。
- **依赖**：无。

### F3 修改主密码、手动锁定、自动锁定（M，已完成：feat/F3-password-lock）

- **背景**：`vault.ChangePassword` 已实现，但没有界面；也没有锁定入口。
- **范围**：
  - 设置面板里“修改主密码”：当前主密码、新主密码、再输一次。保险库密钥 VK 不变，所以本机记住的钥匙和其他设备都不受影响（其他设备同步后改用新主密码）。
  - 命令面板“锁定”：关闭全部会话前先确认（列出将关闭的会话数），然后 `vault.Lock()` 并显示锁定页面。
  - 自动锁定：设置里可选“闲置 N 分钟后锁定”（默认关闭），属于本机设置（F2）。
  - 关闭“在这台设备上记住”的开关。
- **涉及**：`library.go`、`sheets.go`、`palette.go`、`settings.go`。
- **验收**：改主密码后旧主密码解锁失败、新主密码成功（界面测试）；锁定后主机列表不可见、内存里 `a.hosts`/`a.keys` 为空；自动锁定在设定时间后生效（测试里用可注入的时钟）。
- **依赖**：F2。

### F4 主密码派生移出主线程（S，已完成：`feat/F4-async-kdf`）

- **背景**：Argon2id（64 MiB，约 0.1 秒）在主线程执行，设置主密码和解锁时界面会停顿。
- **范围**：`submitSetup`、`submitUnlock` 改为后台执行，期间按钮显示“正在解锁…”并禁用，结果用 `a.post` 回来；重复点击不触发第二次。
- **涉及**：`library.go`、`sheets.go`。
- **验收**：界面测试覆盖“处理中按钮禁用”和“完成后状态正确”；`go test -race` 通过。
- **依赖**：无。

### F5 已知主机管理（S，已完成：`feat/F5-known-hosts`）

- **背景**：信任记录只能在主机菜单里“重置主机密钥”，看不到全部记录，也删不掉已经不存在的主机的记录。
- **范围**：设置或密钥面板里新增“已知主机”列表：地址、密钥类型、指纹、添加时间；可删除单条。
- **涉及**：`knownhosts.go`、新面板。
- **验收**：列表与保险库内容一致；删除后下次连接重新核对指纹（界面测试）。
- **依赖**：无（如 F2 已完成，可放进设置面板）。

### F6 主机改名时更新跳板机引用（S，已完成：`feat/F6-rename-jumps`）

- **背景**：其他主机的 `ProxyJump` 按名称引用跳板机，改名后引用失效。
- **范围**：保存改名时，在同一次 `apply` 里把其他主机 `ProxyJump` 中的旧名称替换为新名称；表单里提示“将同时更新 N 台主机的跳板机设置”。
- **验收**：改名后经它跳转的主机仍能解析链路（单元测试 + 界面测试）。
- **依赖**：无。

### F7 主机搜索与排序（S，已完成：`feat/F7-host-search`）

- **范围**：侧栏搜索框直接过滤（现在点击打开命令面板）；分组可折叠，折叠状态是本机设置。
- **实现**：过滤框匹配名称、用户、地址和分组，不区分大小写；没有匹配时提示。分组标题可折叠，状态写入 `device.json` 的 `collapsedGroups`，不进保险库；正在过滤时暂时展开，避免把结果藏起来。同一分组内按名称排序（不区分大小写，同名保持原顺序）。命令面板改由过滤框右侧的快捷键按钮和 ⌘K 打开。
- **依赖**：F2。

### F8 主机手动拖动排序（S，已完成：`feat/F8-host-drag-order`）

- **范围**：侧栏主机支持鼠标拖拽自由调整在分组内的排序，以及直接拖入其他分组；排序权重写入保险库（随设备同步），未手动调整的主机保持默认按字母排序。
- **实现**：`hosts.Host` 新增 `SortOrder int`（`json:"sortOrder,omitempty"`），登记进 `docs/storage.md`。使用 MyGo 的 `Drag`、`DragOver` 与 `Drop` 实现窗口内拖拽与边框高亮反馈；拖到同组目标行调整前后顺序，拖到其他分组行或折叠标题行跨组归类并更新排序权重，写入保险库。
- **依赖**：F7。

### F9 主机发行版识别图标（S，已完成：`feat/F9-distro-icons`）

- **范围**：识别并展示 Linux 主流发行版（Ubuntu、Debian、CentOS、RHEL、Fedora、Arch、Alpine、openSUSE、Rocky 等）以及 macOS、Windows、FreeBSD 的系统矢量徽标；保留主机专属几何渐变底，无识别时平滑降级为纯斑点图案。
- **实现**：`hosts.Host` 新增 `Distro string`（登记进 `docs/storage.md`）；主机表单提供下拉选择；连接建立后异步轻量探针（`/etc/os-release` 与 `uname -s`）自动识别并静默回写保险库；`design.DistroCoatView` 支持在各处（侧栏、标签页、窗格卡片、命令面板、密码弹窗）统一展示。
- **依赖**：无。

---

## C 连接

### C1 快速连接（S，已完成：`feat/C1-quick-connect`）

- **范围**：命令面板输入 `user@host[:port]` 时出现“连接 user@host”选项，直接连接临时主机（不保存）；连接成功后，标签上提供“保存为主机”。
- **涉及**：`palette.go`、`app.go`（临时主机不在保险库里，`rememberCredentials` 已跳过非保存主机）。
- **验收**：界面测试覆盖临时连接、保存为主机后出现在侧栏；临时主机的密码不被保存。
- **依赖**：无。

### C2 多步验证（keyboard-interactive）（M，已完成：`feat/C2-keyboard-interactive`）

- **背景**：现在只回答单个隐藏输入的提示；服务器要求多步验证（OTP、多个问题）时直接报错。
- **范围**：
  - `core/sshconn`：`Config` 增加回调 `Challenge func(name, instruction string, questions []Question) ([]string, error)`，在连接 goroutine 里调用。
  - 应用层：通过 `a.post` 弹出面板，逐题显示（回显与否按服务器要求），用 channel 等待回答，取消时返回错误。
  - devsshd 增加 keyboard-interactive 模式用于测试。
- **验收**：sshconn 单元测试覆盖多问题、取消、超时；界面测试覆盖回答 OTP 后连接成功。
- **依赖**：无。

### C3 TOTP 自动填充（M，已完成：`feat/C3-totp`）

- **范围**：主机记录增加 TOTP 密钥（属于秘密，`requireProtection`）；多步验证遇到验证码问题时自动填写；主机表单里可粘贴 `otpauth://` 链接。实现 RFC 6238（标准库 `crypto/hmac` 即可）。
- **验收**：RFC 6238 测试向量通过；界面测试覆盖自动填写。
- **实现**：`core/totp` 支持 SHA1、SHA256、SHA512，以及 6/8 位和自定义周期。问题文本不像验证码时仍交给用户。不支持 HOTP。
- **依赖**：C2。

### C4 自动重连与会话恢复（M，已完成：`feat/C4-auto-reconnect`）

- **范围**：
  - 网络中断（保活失败）时自动重连，指数退避（1、2、4…最多 30 秒），窗格显示“正在重连（第 N 次）”，可取消；重连成功后在原窗格打开新 shell。
  - 启动时恢复上次打开的标签和窗格布局（本机设置，不同步），可在设置里关闭。
- **涉及**：`app.go`（`watchLatency`、窗格树）、`settings.go`。
- **验收**：测试里关闭再启动 devsshd（同一端口、同一主机密钥：给 devsshd 增加固定主机密钥选项），会话自动恢复；恢复布局的界面测试。
- **依赖**：F2。

### C5 本地终端（S，已完成：`feat/C5-local-terminal`）

- **背景**：MyGo 终端插件自带在伪终端里运行本机 shell 的能力（`terminal.New(terminal.Options{})`）。
- **范围**：侧栏和命令面板“本地终端”；本地标签没有文件抽屉的 SFTP（以后可以接本地文件）；窗格拆分照常。
- **验收**：macOS 上打开本地终端运行命令（界面测试）；Windows、Linux 上手动验证（随 R1、R2）。
- **依赖**：无。

### C6 ssh-agent 转发（S，已完成：`feat/C6-agent-forward`）

- **范围**：主机选项“转发 ssh-agent”（默认关闭，开启时提示安全风险）；`core/sshconn` 用 `agent.ForwardToRemote`。
- **验收**：经跳板机连接后，在目标主机上 `ssh-add -l` 能看到本机 agent 的钥匙（集成测试）。
- **实现**：选项写在主机记录 `forwardAgent`。连接目标时转发；本机没有 agent 则整次连接失败并说明原因。开发服务器会去掉继承来的 `SSH_AUTH_SOCK`，避免测试误把本机套接字当成转发成功。

### C7 证书与硬件密钥（L，OpenSSH 用户证书已完成；FIDO2 已拍板走系统 ssh-agent 透传）

- **范围**：OpenSSH 用户证书（`*-cert.pub`）认证已完成（`feat/desktop-i18n-cert-refactor`）。
- **实现（OpenSSH 用户证书）**：`core/keys/cert.go` 校验用户证书类型与公钥匹配并提取 Key ID / Principals / 有效期 / CA 指纹；`keys.Key` 新增可选 `certificate` 字段（兼容 `vault.JSONChange`）；`core/sshconn` 通过 `ssh.NewCertSigner` 支持直连与跳板机证书登录；密钥面板支持导入时自动预填同目录 `<key>-cert.pub`、手动选择/粘贴、列表状态徽章与详情页附加/更换/清除。
- **决策记录（2026-12-23）**：FIDO2 硬件密钥（`sk-ed25519`）走系统 `ssh-agent` 透传方案，不引入 `libfido2` / CGO 依赖；归入 `K1` 内置 SSH Agent 一并兼容透传。

### C8 协议扩展：Telnet 与 串口 Serial（M，已完成：`feat/C8-telnet-serial`）

- **范围**：协议扩展，支持标准 Telnet（RFC 854、RFC 857、RFC 858、RFC 1073 NAWS、RFC 1091 TTYPE）以及跨平台串口 Serial 通信（POSIX termios 及常用波特率配置），复用冷色终端界面与 ZMODEM 传输。
- **实现**：
  - `core/telnet`：纯 Go 标准库实现 Telnet 协商客户端，支持窗口大小自适应上报、终端类型协商与命令转义。
  - `core/serial`：基于 termios 的串口设备驱动，支持波特率（9600 至 230400）、8N1 原始流式读写与终端适配。
  - `hosts.Host` 扩展 `Protocol`（"ssh" / "telnet" / "serial"）与 `BaudRate`，登记进 `docs/storage.md`。
  - 表单支持协议分流切换，串口模式提供波特率选择并隐藏无关 SSH 字段；应用层统一桥接终端字符流。
- **依赖**：无。

---

## T 终端

### T1 终端设置（M，已完成：feat/T1-terminal-settings）

- **范围**：字体（优先已安装的等宽字体）、字号、行高、光标样式、回滚行数、配色主题（MyGo 终端插件自带 Ghostty 的主题列表，浅色和深色各选一套）。设置随同步。单主机手动覆盖主题（生产机不强制变红）已拍板归入 `T8`。
- **涉及**：`design/tokens.go`（`Terminal`、`TerminalFont` 改为读设置）、`settings.go`、设置面板。
- **验收**：修改后已打开的终端立即生效；重启保留；对比度测试仍然通过（`design/tokens_test.go`）。
- **依赖**：F2。

### T2 终端内搜索（S，已完成：`feat/T2-terminal-search`）

- **背景**：终端插件自带搜索（见 MyGo 文档 plugins/terminal.md 的 Search 一节）。
- **范围**：⌘F 打开搜索条，上一个/下一个。（原计划的“区分大小写”开关不做：MyGo 终端插件的搜索固定对 ASCII 字母不区分大小写，没有提供选项。验收时确认。）
- **验收**：界面测试覆盖搜索命中与跳转。

### T3 广播输入（M，已完成：`feat/T3-broadcast`）

- **范围**：把键盘输入同时发送到选中的多个窗格（批量操作多台服务器）；开启时窗格边框明显标记，避免误操作；生产环境的窗格加入广播时二次确认。
- **已知限制**：本机终端作为输入源时只转发字母、数字、空格和常用控制键（回车、Tab、退格、方向键、Ctrl+字母等），标点、符号和输入法上屏的整段文字不广播——这些按键的字节编码跟随终端和输入法设置，猜错会发出错误字节，宁可少发。远程窗格作为输入源时按收到的原始字节转发，不受此限制。
- **验收**：界面测试覆盖输入同时到达多个窗格；生产环境确认。

### T4 会话日志（M，已完成：`feat/T4-session-log`）

- **范围**：可选把终端输出记录到用户选择的目录（纯文本，去掉控制序列）；默认关闭；日志文件不进保险库。
- **验收**：日志内容与终端显示一致（单元测试去除控制序列）。
- **实现**：开关和目录写在本机 `device.json`。只记录远程窗格；去掉颜色和控制序列，回车、退格作用在当前行。光标定位和清屏不模拟，全屏程序的日志不是屏幕回放。本地终端的输出由插件直接读取，不记录。日志文件权限 0600。

### T5 关键词高亮（M，不做，方案：`docs/proposals/T5-highlight.md`）

- **范围**：按规则高亮终端输出（如 `ERROR` 红色、`WARN` 黄色）；规则随同步。需要先确认终端插件是否支持按内容着色，不支持时提交方案再做。
- **结论**：已确认不做。MyGo v0.8.1 终端插件不支持非破坏性叠加着色；自绘浮层或写入 ANSI 都会破坏复制与全屏程序，实时正则匹配也会影响高吞吐性能并容易误染已有配色，且终端内搜索（`⌘F`）已能满足定位需求。

### T6 代码片段（M，已完成：`feat/T6-snippets`）

- **范围**：保险库新记录类型 `snippet`（名称、内容、可选变量）；命令面板搜索并发送到当前窗格；多行内容发送前确认。
- **实现**：变量不单独存字段，写在正文里，形如 `{{name}}`（名称是英文字母或下划线开头，内侧可以有空格）。命令面板按名称和正文搜索，排在主机后面、操作前面；面板里也可以新建、编辑、删除。多行（去掉末尾换行后仍多于一行）发送前确认，默认按钮是取消。片段里常有口令，保存前一律要求保险库已加密。没有当前终端时只提示，不把正文放进提示。填写的变量值只用于这一次发送。
- **验收**：界面测试覆盖新建、搜索、发送；变量替换单元测试。

### T7 服务器监控面板（M，已完成：`feat/T7-server-monitor`）

- **范围**：在活动远程窗格状态栏提供实时系统监控：CPU 利用率、内存已用与百分比、根分区磁盘占用、上下行网络瞬时吞吐；零服务器端守护进程依赖，极低轮询开销，支持一键展开/折叠。
- **实现**：基于 `/proc/stat`、`/proc/meminfo`、`/proc/net/dev`、`/proc/loadavg` 与 `df` 实现单次往返轻量探针；仅当监控开启且非本地终端时每 3 秒后台采样一次；冷调自适应排版展示，高负载预警；补充数据解析与速率计算单元测试。
- **依赖**：无。

---

## S 同步

### S1 WebDAV 同步（L，已完成：`feat/S1-webdav`）

- **范围**：
  - 同步引擎（`sync.go`，应用层或新的 `core/syncer`）：下载远端 `vault.json` → `vault.Merge` → 上传合并结果。上传用 `If-Match`（ETag）防止覆盖别人刚上传的版本，冲突时重新下载合并再上传，最多重试 3 次。
  - WebDAV 客户端只需要 GET、PUT、PROPFIND/HEAD（标准库 `net/http` 实现，不加依赖）。
  - 触发时机：启动解锁后、每次本地写入后（去抖 3 秒）、每 5 分钟、手动“立即同步”。
  - 同步账号密码属于秘密：存进保险库还是本机设置需要权衡（存保险库则新设备要先拿到保险库才能拿到账号，形成鸡生蛋）。建议：WebDAV 地址和账号存本机设置，密码存系统安全存储。
- **验收**：用本地 WebDAV 测试服务器（可用 `golang.org/x/net/webdav` 在测试里起一个）验证：两台“设备”各自修改后同步，结果一致；并发上传时 ETag 冲突能重试成功；断网时不丢本地修改，恢复后补同步。
- **实现**：引擎在 `core/syncer`（标准库 HTTP，无新依赖）。地址和账号在 `device.json`，密码在系统安全存储。解锁后、本地写入去抖 3 秒、每 5 分钟，以及命令面板“立即同步”都会触发。设置面板是 S2。`golang.org/x/net/webdav` 会发 ETag 但不检查 `If-Match`，测试里在它外面补了这一层。
- **依赖**：F2。

### S2 同步设置与状态（M，已完成：`feat/S2-sync-settings`）

- **范围**：设置面板“同步”：服务地址、账号、测试连接、启用/停用、上次同步时间、错误信息；侧栏底部显示同步状态（不打扰的小图标）。
- **实现**：设置页第三段。保存走 `configureSync`：地址和账号进 `device.json`，密码只进系统安全存储，留空表示不改已存密码。测试连接只做一次 GET，文件还不存在也算连上。侧栏在开启同步或正在同步、同步失败时显示状态，点击打开同步页。自动失败仍不弹 toast。
- **依赖**：S1。

### S3 新设备加入（M，已完成：`feat/S3-restore`）

- **范围**：首次启动（本地没有保险库或保险库为空）时提供“从同步恢复”：填写同步服务 → 下载 → 输入主密码解锁 → 完成。本地已有数据时提示合并而不是覆盖。
- **实现**：空保险库有自己的 VaultID，不能 `Merge`。`Vault.Adopt` 只在本地没有任何记录时整份换上远端文件。侧栏空状态的“从同步恢复”下载后进入锁定页，用原来的主密码解锁。已有数据的设备第一次开启同步时弹出“与已有数据合并？”，默认取消；确认后仍走按记录合并。
- **验收**：界面测试覆盖空设备加入；已有数据的设备加入后两边数据合并。
- **依赖**：S1。

### S4 S3 兼容存储（M，已完成：`feat/S4-s3-sync`）

- **范围**：AWS S3、Cloudflare R2、MinIO 等。用条件写入（`If-Match`）防覆盖。纯 Go 标准库实现 AWS SigV4 认证签名，不引入外部重型 SDK。
- **实现**：`core/syncer/s3.go` 支持标准 AWS SigV4 计算与路径模式（Path-Style）；设置与恢复面板支持直接输入 `s3://bucket/vault.json`（支持带 `endpoint` 和 `region` 参数），凭据（AccessKey/SecretKey）存入系统安全存储；两端并发修改时经由 ETag 乐观锁触发重新拉取并由混合逻辑时钟在本地完成合并后再上传，集成测试覆盖两设备收敛与空设备恢复。
- **依赖**：S1。

### S5 同步文件夹（S，已完成：`feat/S5-sync-folder`）

- **范围**：把保险库副本放进用户选择的文件夹（iCloud Drive、Dropbox、Syncthing），监听文件变化后合并。只适合桌面；要处理同步软件生成的“冲突副本”文件（逐个合并后删除，删除前确认）。
- **实现**：设置页选择文件夹，路径记在 `device.json` 的 `syncDir`。本地修改后立刻把加密的 `vault.json` 写进该文件夹；每 5 秒读回，有变化就 `Merge`。识别 Syncthing 的 `.sync-conflict-` 和 Dropbox / Nextcloud 的 `conflicted copy`。删除前用确认框，默认取消；取消后同一份文件不再反复问，文件变化后才再问。不用新依赖，轮询而不是文件系统监听。文件夹里若是另一个保险库，不覆盖。
- **依赖**：S1。

---

## P 文件（SFTP）

### P1 上传与下载（M，已完成：`feat/P1-upload-download`）

- **范围**：文件抽屉里右键下载到本地（选择保存位置）、上传本地文件（文件选择框）；传输队列显示进度、速度、取消；大文件不一次读进内存。
- **涉及**：`core/sshconn/sftp.go`（流式读写）、新文件 `files.go`、`view.go` 的 `filesDrawer`。
- **验收**：sshconn 单元测试覆盖 100 MB 文件传输的内存占用不随文件大小增长；界面测试覆盖上传、下载、取消。
- **依赖**：无。

### P2 文件操作（S，已完成：feat/P2-file-operations）

- **范围**：新建文件夹、重命名、删除（确认）、查看与修改权限、复制路径。
- **依赖**：P1（共用 `files.go`）。

### P3 拖放（M，已完成：`feat/P3-drawer-transfer`）

- **范围**：从 Finder/资源管理器拖进文件抽屉上传；从抽屉拖到桌面下载（MyGo 的拖放 API）；抽屉里选择文件夹上传、下载文件夹。
- **拖到终端（已在 main）**：用 SFTP 传到终端当前目录（shell 用 OSC 7 上报的目录，没有上报时传到主目录并提示）；同名文件逐个确认。文件夹：远端已有同名文件夹时合并进去，有同名文件时只问一次（全部替换 / 全部跳过 / 取消）；符号链接和特殊文件跳过并提示；远端同一位置类型不同（文件对文件夹）时说明原因并停止；传输队列里显示成一行，按文件数和字节汇总进度；取消时保留已传完的文件。终端控件自己接收拖放且在最里层，所以只在有文件悬停时铺一层接收层（`view.go` 的 `dropLayer`），平时不影响终端的鼠标操作。本地终端保持默认行为：粘贴路径。
- **抽屉（本分支）**：拖进抽屉上传到抽屉当前列出的目录，不是终端工作目录。工具栏“上传文件夹”选择本地文件夹，规则与拖文件夹相同。目录行菜单“下载文件夹”递归下载，不跟随符号链接；本地已有同名文件或文件夹时不覆盖。取消时保留已下完的文件。
- **拖到桌面**：早期 MyGo `v0.8.1` 的 `transfer.FileData` 不支持文件承诺，只能先下载临时副本再拖一次。升级至 MyGo `v1.0.0-beta.16` 后，macOS 与 Windows 上的远程普通文件（含多选批量）改为在移出窗口边界时通过 `mygo.StartFileDrag` + `transfer.FilePromise` 流式直出（`Files.DownloadTo`），松手前不下载、不落本地临时目录，支持传输队列实时进度与取消（不支持暂停/重试）；文件夹及不支持 `FilePromise` 的平台（Linux 返回 `errors.ErrUnsupported`）保留既有两步回退（只声明复制，窗口关闭时删除临时目录）。
- **依赖**：P1。

### P4 内置编辑器（L，已完成：`feat/P4-editor`）

- **评估**：MyGo v0.8.1 的 `ui.TextBuffer` 加 `TextAreaBuffer` 可以编辑纯文本，字符串绑定每次都会复制全文，所以用文本缓冲。`ui/richtext` 是富文本，不适合当代码编辑器。文本框没有按规则着色的接口，语法高亮后做，本分支不另画一层文字、也不往文件里插颜色码。
- **范围**：文件抽屉里对普通文件右键“编辑”。保存写回该路径；打开时记下大小和修改时间（精确到秒），保存前再看一次，不一致就问“仍然保存”或“取消”（取消是默认按钮）。超过 1 MB 不读正文。含 NUL、不是合法 UTF-8、符号链接、目录和其他特殊文件都拒绝。macOS 用 ⌘S 保存，其他平台用 Ctrl+Shift+S，和现有应用快捷键同一套修饰键。锁定保险库时丢掉未保存的编辑。
- **不做**：语法高亮、换行符转换、保留原来的权限位（写回走现有上传，先写临时文件再改名）。同一秒内大小也没变的替换发现不了。
- **验收**：`TestReadLimitedRejectsBinaryHugeAndSymlink`、`TestWriteFileDetectsRemoteChange`、`TestEditorSavesConflictAndDiscard`、`TestEditorRejectsBinaryAndHuge`。
- **依赖**：P1。

### P6 终端里的 rz/sz（ZMODEM）（M，已完成：`feat/P6-zmodem`）

- **背景**：在终端里直接 `rz` 上传、`sz` 下载是很多人的习惯，不用另开文件窗口。lrzsz 和 Netcatty 都是 GPL，`core/zmodem` 按 Forsberg 的协议文档自己实现。
- **范围**：识别终端输出里的 ZMODEM 起始信号；`rz` 时弹出可多选的文件选择框，`sz` 时在第一个文件到达时问保存文件夹（同一次传输只问一次）；窗格里显示进度，可以取消（按钮或 Ctrl+C）；收到的文件先写临时文件，完成后才改名，同名不覆盖、自动编号。
- **安全**：对端给的文件名只取最后一段并去掉控制字符；ZCOMMAND（远程执行命令）一律拒绝。lrzsz 的等待时间有限（实测 rz 约 50 秒、sz 发出文件信息后 60 秒），用户考虑太久时直接放弃、不再向连接写任何东西，避免数据被 shell 当成命令执行。
- **不支持**：断点续传、压缩、tmux 里的 rz/sz（tmux 会改写数据流）、上传文件夹。
- **验收**：`core/zmodem` 与真实 lrzsz 互通测试（需要本机安装 lrzsz，没有时跳过）；端到端测试在开发用 SSH 服务器上运行真实的 rz/sz。

### P5 双栏文件浏览（M，已完成：`feat/P5-dual-pane`）

- **范围**：文件抽屉并排两栏。左侧是本机目录（默认主目录，测试里换成临时目录），右侧仍是当前会话的远程目录。把文件或文件夹从一侧拖到另一侧就传输：传到远端沿用上传的替换确认和文件夹合并；下到本机时本地已有同名文件或文件夹则不覆盖。拖到文件夹行上时，放进那个文件夹。同一栏里松开不传输。
- **和拖到桌面的关系**：窗口内拖动用 MyGo 的 `Drag`/`Drop`。升级至 MyGo `v1.0.0-beta.16` 后，macOS 和 Windows 的远程普通文件（含左侧 `peer` 远程栏与多选文件）移出窗口瞬间自动移交 `mygo.StartFileDrag` + `transfer.FilePromise` 流式直出到 Finder / 资源管理器；文件夹与 Linux 回退为松手在窗口外后准备临时副本、下一次拖动再交给系统。
- **验收**：`TestDualPaneDragsBothWays`；拖到桌面由 `TestDragOutOffersFileAfterDownload`、`TestDragOutSeparatesTabs`、`TestDragOutFilePromiseSingleAndMultiFile`、`TestDragOutFilePromiseCancelAndCloseTab`、`TestDragOutFilePromiseFallbackForDirAndUnsupported` 与 `TestDragOutPreservesInWindowDualPaneDrop` 覆盖。
- **依赖**：P3。

---

## N 网络

### N1 端口转发（M，已完成：`feat/N1-port-forward`）

- **范围**：本地转发（`-L`）、远程转发（`-R`）、动态转发（SOCKS，`-D`）。规则存进保险库（记录类型 `forward`），可以绑定主机并随连接自动开启；列表显示状态和流量。
- **验收**：sshconn 集成测试覆盖三种转发；界面测试覆盖规则的增删和启停。
- **实现**：监听地址留空时用 127.0.0.1。动态转发只支持无认证的 SOCKS5 CONNECT。开发服务器的远程监听同样只允许回环地址。绑定主机的规则在该主机的会话建立时开启，最后一条会话断开或重连时关掉再开。

---

## R 发布

### N2 代理独立管理与跳板机选择（M，已完成：`feat/N2-jump-and-proxy`）

- **背景**：跳板机和代理原先直接手输；跳板机应直接选择已保存的主机按需配置多跳，代理应独立管理并供多台主机选择复用，两者默认收起。
- **范围**：
  - 保险库新增独立加密记录类型 `proxy`，侧栏及命令面板新增“代理”管理面板，支持增删改查及代理认证密码保护。
  - 主机表单中“跳板机”和“代理”默认隐藏，提供“添加跳板机”“使用代理”按需展开。
  - 跳板机支持下拉选择主机、多级追加或删除每一跳；代理支持下拉选择已有配置及快捷新建。
  - 连接时自动解析选中的代理配置，引用的代理已删除时明确报错。
- **涉及**：`core/hosts/hosts.go`、`library.go`、`app.go`、`hostform.go`、`hostroute.go`、`proxypanel.go`、`view.go`、`palette.go`。
- **验收**：单元测试与全量界面测试覆盖跳板机循环检测、代理增删改查、密码加密存储与删除级联修复。
- **依赖**：无。

### R1 Windows（M，进行中：`feat/ux-and-platform-expansion`）

- **范围**：实现 Windows 原生串口驱动（`core/serial/serial_windows.go`，Win32 Overlapped I/O 与注册表 `HARDWARE\DEVICEMAP\SERIALCOMM` 枚举）、`app.go` `shortPath` 反斜杠路径兼容、`GOOS=windows go vet ./...` 与 `GOOS=windows go test -c` 编译验证，以及快捷键（Ctrl+Shift）、Windows 凭据管理器等平台适配。
- **验证边界**：已在 Linux 环境下完成 Windows 交叉静态检查与测试二进制编译；Windows 桌面原生运行、COM 串口硬件读写及无 PTY 环境测试仍需在 Windows 机器/CI 完成并补充截图。

### R2 Linux（M，已完成（headless/SSH 与降级测试）：`feat/ux-and-platform-expansion`）

- **范围**：同 R1。重点：无 Secret Service（`errors.ErrUnsupported`）时自动隐藏“在这台设备上记住主密钥”并优雅降级为每次输入主密码；Linux 桌面环境与全量测试通过。
- **实现**：`library.go` 新增 `probeDeviceSecrets()` 与 `deviceAvailable()`，统一隔离处理 `errors.ErrUnsupported`；已在 Debian 12 Linux 环境下完成全量测试验证（全部子包与 195 个根包用例按无重叠分批完成 `-race -count=1` 覆盖，并执行单次完整 `go test -count=1 ./...`；`rz`/`sz` 互通测试因环境未安装 `lrzsz` 自动跳过；GTK3 真机图形桌面截图仍待桌面环境补充）。

### R3 签名与公证（S，需决策：暂时不做）

- **决策结果**：经评估与项目所有者确认，因需每年支付 Apple Developer Program（$99/年）与商业代码签名证书费用，现阶段暂不采购开发者账号与商业证书，签名与公证暂时不做。主推免签名的开源分发与 Homebrew Cask 升级通道。
- **范围**：若未来启动商业分发或上架需求再行采购配置；暂不排期。

### R4 版本检查与更新提示（M，已完成：`feat/R4-update-check`）

- **背景**：在未购买商业代码签名证书及 Apple 公证的情况下，客户端就地二进制文件覆写与原地重启容易受到 macOS Gatekeeper 拦截或损坏钥匙串凭据；因此采用主流开源实践：应用内检测 GitHub Releases 最新版本与发布日志，并联动已有 Homebrew Cask 渠道升级。
- **范围**：
  - 纯 Go 实现语义化版本比对（`compareVersion`、`isNewerVersion`），支持 `vX.Y.Z` 及预发布版本比对。
  - 异步请求 GitHub Releases latest API 获取最新 Release 版本、发布说明、下载网页与发布时间。
  - 设置面板（“通用”标签页）新增“关于与更新”区块：展示当前版本号（`appVersion`）、“检查更新”按钮、检查状态提示，以及“启动时自动检查更新”开关（写入本机 `device.json`，默认开启）。
  - 发现新版本时弹出冷调毛玻璃浮层（`updateDialog`），展示版本号、发布日期与更新日志摘要，提供一键“复制升级命令”（`brew upgrade serval`，自动避开 Gatekeeper 拦截）与“前往 GitHub 下载”（通过 `openURL` 唤起系统浏览器）。
  - 命令面板（`⌘K`）支持搜索“检查更新”并直接触发。
  - 系统链接调用函数 `a.openURL` 接入 `mygo.Shell.OpenExternal` 并在 `dialogs.go` / `main_test.go` 接线检验。
- **验收**：单元测试与全流程界面测试全覆盖（`update_test.go`，覆盖版本比较边界、API 响应解析、手动检查最新状态、发现新版本弹窗交互、剪贴板复制命令、浏览器链接唤起、设置自动检查持久化与命令面板触发）。

### R5 英文界面（M，已完成：`feat/R5-english`）

- **范围**：界面文字放在 `locales/zh-Hans.json`（源语言）和 `locales/en.json`。`go tool mygo generate` 写出 `locales/catalog_gen.go`，必须一并提交，`go test` 才不必再跑生成器。改文案后重新生成。
- **语言**：不在应用里写死。MyGo 在这两种语言里选系统偏好最匹配的一种，没有匹配时用简体中文。macOS 系统设置里指定本应用的语言也会在下次启动生效（MyGo 读该应用的 `AppleLanguages`）。没有单独的语言菜单。
- **不翻译的数据**：「我的主机」是没填分组时写进保险库的分组名。复制主机生成的「副本」、未命名私钥的默认名按保存时的界面语言写进记录，之后不再重译。打开中的错误提示也停在出现时的语言。
- **测试**：`main_test.go` 把目录语言钉在 `zh-Hans`，现有点击测试仍按中文。`TestEnglishCatalogRenders` 临时切到英文，确认空状态和侧栏按钮。真机冒烟由 `tools/e2e/run.sh` 设置 `MYGO_LOCALE=zh-Hans`。
- **验收**：`TestEnglishCatalogRenders`；中文点击测试不因语言目录失败。

### R6 性能基准重测（S，已完成 Linux amd64 微基准重测）

- **背景**：README 里部分内存和吞吐数据是界面重做前测的。
- **测量环境与命令**（Go `1.27.3` + MyGo `v1.0.0-beta.15`，Linux `6.18.65` x86_64 无头虚拟机，4 vCPU `Intel(R) Xeon(R) Platinum 8581C CPU @ 2.10GHz`）：
  ```bash
  go test -bench=. -benchmem -count=3 -run=^$ . ./core/vault ./core/sshconn ./core/zmodem
  ```
- **微基准结果（3 次中位数）**：

  | 基准 | 中位耗时 | 吞吐 | 内存 | 分配次数 |
  |---|---|---|---|---|
  | `BenchmarkUIFrameRender-4`（50 台主机稳态帧渲染） | `4,626 ns/op`（约 4.6 µs） | — | `0 B/op` | `0 allocs/op` |
  | `BenchmarkVaultApply1000-4`（1,000 条加密记录写入） | `8.25 ms/op`（`8,251,433 ns/op`） | — | `1,022,896 B/op` | `1,051 allocs/op` |
  | `BenchmarkSFTPDownload4MB-4`（回环 4 MB 下载） | `16.73 ms/op` | `250.70 MB/s` | `18,983,140 B/op` | `6,966 allocs/op` |
  | `BenchmarkSFTPUpload4MB-4`（回环 4 MB 上传） | `22.76 ms/op` | `184.30 MB/s` | `10,611,329 B/op` | `3,220 allocs/op` |
  | `BenchmarkDetectorScan-4`（ZMODEM 帧头扫描） | `76.45 ns/op` | `38,509.69 MB/s`（约 38.5 GB/s） | `0 B/op` | `0 allocs/op` |

- **范围说明**：macOS `.app`/`.dmg` 包体积、真机 RSS 与空闲 CPU 仍沿用历史 Apple M2 Max 实测数据，待在 macOS 硬件上重新测量更新。

### v0.13 迭代已落地项（`feat/v0.13-sprint`）

- **CI 质量门禁**：在 `.github/workflows/check.yml` 与 `release.yml` 中加入 Linux `lrzsz`（`rz`/`sz` 互通测试）、核心包 `-race` 竞态检查与根包界面测试（`go test -count=1 -timeout 10m .`）。
- **内置编辑器升级**：`editor.go` 迁至 `ui/editor` + `ui/syntax`，支持语法高亮与语言徽章、查找替换、撤销重做与冷调靛蓝主题。
- **可复用身份（`identity`）**：新增 `core/hosts/identity.go` 与 `identitypanel.go`，支持在多台主机间复用用户名、私钥、密码与 TOTP，连接成功后按“记住”写回原身份，删除时原子解除绑定并保留主机用户名。
- **可选生物识别 / 系统用户验证解锁**：接入 `mygo.Secrets` 的 `SecretPresenceUser` 与 `Prompt(reason).Get(key)`，开启时跳过无提示直解，避免误触发系统弹窗。
- **中英文多语言全量补齐**：主界面、表单、面板、双栏 SFTP、广播、同步、更新、密钥、OpenSSH 证书、设置、AI Agent、行内 AI、MCP 与 AI 设置页全部迁入 `locales/zh-Hans.json` 与 `locales/en.json`（共 1,901 个键；保留底层 LLM 系统提示词、MCP 工具 schema 描述与历史提供商匹配兼容分支），并扩展 `i18n_test.go`（`TestLocaleCatalogParity` + `TestEnglishCatalogPagesRender` + `TestEnglishAICatalogPagesRender`）。

---

## M 移动端

### M1 移动端双端基础框架与可行性验证（M，代码已落地 `feat/M1-mobile-ios-android`，待真机验证）

- **当前决策（2026-12-23 / 2027-01-02 更新）**：走 **MyGo 一体化原生移动端**（`ui/mobile` + `plugins/terminal` + `Options.Conn`），**Android 与 iOS 双端同步推进**；单仓按 build tags 复用 `core/`（全部 14 个子包已验证 `GOOS=android GOARCH=arm64 CGO_ENABLED=0 go vet ./core/...` 通过）、`design/`、`locales/` 与共享状态逻辑（若真机 PoC 体验不达标，再评估回退至 `core/` + `gomobile`/C-ABI + 原生 SwiftUI/Compose 路线）。
- **前置条件状态**：
  1. ~~MyGo 正式发布包含 **Android / iOS 预编译 `libghostty-vt`** 的版本~~（**已满足**：MyGo `v1.0.0-beta.20` 已内置 `android-arm64`、`android-amd64`、`ios-arm64`、`ios-simulator-arm64` 预编译产物）；
  2. MyGo `v1.0.0-beta.16+` 已提供移动端触控滚动、长按选词复制、`KeepFocus()` 不收起软键盘、`Power.KeepRunning`（iOS 后台任务 / Android 前台保活服务）与双端自适应 `ui/mobile`（Cupertino / Material）；
  3. 首期已定为 **Android + iOS 双端同步开发**。
- **已完成代码与桌面无头测试（`feat/M1-mobile-ios-android`）**：
  - `mygo.json`：配置 iOS（`minimumSystemVersion: "17.0"`、`distribution: "unsigned"`、横竖屏、`NSFaceIDUsageDescription`）与 Android（`minSdk: 26`、`USE_BIOMETRIC`、冷调深蓝启动屏 `#0B1020`）；
  - 入口拆分：`main.go`（`//go:build !android && !ios`）与 `main_mobile.go`（`//go:build android || ios`），移动端在 `WhenReady` 后通过 `mygo.App.Path(mygo.PathUserData)` 定位沙盒数据目录，不依赖桌面 `os.UserConfigDir()` 与 `~/.ssh/known_hosts`，接入 `Power.KeepAwake` / `Power.KeepRunning` / `Power.OnLockScreen` / `OnSuspend` / `OnResume` / `Network.OnChanged` / `Haptics`；
  - 移动端 UI 与终端（`mobile_view.go`、`mobile_terminal.go`，无平台 build tag 以便桌面竞态回归）：
    - 窄屏锁定页（主密码、记住密钥、生物识别解锁）、`mobile.BottomBar` 三标签架构（主机 / 终端 / 设置，带活动会话徽章）；
    - 主机页：实时搜索、下拉触发云端同步（`PullToRefresh`）、空保险库 WebDAV/S3 恢复引导、分组 `mobile.Section`、非嵌套主机行与 `mobile.ActionSheet` 主机操作表；
    - 终端页：保持运行中 `terminal.View` 切换不销毁重挂、顶栏会话切换抽屉（`mobile.Sheet`）与延迟展示、只读保护切换、断线重连横幅、底部 `.KeepFocus()` 扩展键工具条（粘滞 `Ctrl`/`Alt`、`Esc`/`Tab`/方向键/`^C`/符号键/翻页键与右侧固定粘贴键），并通过 `Options.OnKey` / `Options.OnText` 消费粘性修饰键；
    - 设置页：WebDAV/S3 同步配置抽屉与云端恢复入口、睡眠/锁屏自动锁定、生物识别解锁开关、外观/字号步进/最小对比度/生产只读默认保护与安全锁库；
  - 自动化测试（`mobile_test.go`）：在 `390×844` 视口下以 `mobile.Cupertino`（iOS）与 `mobile.Material`（Android）双外观跑通锁定解锁、搜索过滤、真实 `devsshd` SSH 握手、粘性 `Ctrl`/`Alt`、粘贴、只读拦截、`KeepRunning` 生命周期、空库引导与设置持久化（`-race` 通过且 MyGo 响应式诊断计数全为 0）。
- **待真机/本机环境验证（需在安装 Xcode / Android NDK 的本机运行）**：
  - [ ] 运行 `go tool mygo doctor` 与 `go tool mygo dev -platform ios` / `go tool mygo dev -platform android`，验证双端真机/模拟器编译、启动与解锁桌面端导出的 `vault.json` + WebDAV/S3 同步；
  - [ ] 实测 Argon2id（`t=3, m=64 MiB, p=4`）在中低端手机上的派生耗时与内存峰值，记录进文档并决定是否需要移动端 KDF 参数策略；
  - [ ] 真机实测终端触摸滚动、长按选字复制、中文/英文软键盘 IME 输入、生物识别（Face ID / Touch ID / Android BiometricPrompt）以及点击扩展键工具条时软键盘保持不收起，并补齐真机截图。
- **已完成前置解耦（`refactor/mobile-ready-app-split`）**：已在桌面端完成跨端引导与生命周期抽离（`bootstrap.go`：`appBootstrapOptions`、`bootstrapApp`、`startAppLifecycle`、`shutdownApp`），并将 `view.go`、`aiagent.go`、`keyspanel.go`、`hostform.go`、`sync.go` 拆分为状态/逻辑文件与桌面视图文件。
- **依赖**：S1（已完成）；MyGo `v1.0.0-beta.20` 移动端底座（已就绪）。

---

## A AI 助手

### A1 运维 AI 助手（M，已完成：`feat/A1-ai-assistant`）

- **范围**：面向运维的 AI 智能助手，支持自然语言需求生成针对当前操作系统的精准 Shell 命令、终端报错自动分析诊断。支持 OpenAI 兼容 API（自定义 BaseURL、APIKey、Model），安全红线：命令绝不自动执行（只填入终端缓冲区，且高危指令弹窗二次核对确认）。
- **实现**：
  - `core/ai`：纯 Go 标准库实现 OpenAI 兼容客户端（Chat Completions API），支持 Markdown 代码块与 JSON 双模式命令解析、高危指令模式识别（`IsDangerousCommand`）。
  - 设置面板：增加“AI”标签页，支持配置 BaseURL、Model、API Key，提供即时连通性测试；API Key 随加密保险库（`vault.json`）加密存储并支持跨设备同步。
  - 交互界面：侧栏快捷按钮与快捷键（⌘I / Ctrl+Shift+I）呼出玻璃浮层；命令面板支持一键唤起；提供一键复制与“填入终端（需确认）”。
- **验收**：单元测试与界面测试全覆盖（`aipanel_test.go`、`core/ai/client_test.go`）。

### A2 AI Agent 助手（L，已完成：`feat/A2-ai-agent`）

- **范围**：将运维助手升级为右侧可调宽度停靠式 AI Agent（支持直接连入当前 SSH / 本机终端进行多轮自动排查），配备三级权限控制（自动执行 / 确认执行 / 只读观察），自动执行模式下高危指令仍强制拦截确认。支持 OpenAI SSE 流式输出、Thinking 思考过程折叠展示、工具执行卡片、原生 Markdown 表格与代码块渲染、Token 消耗统计、多配置切换与 `@` 上下文 / `/` 斜杠命令。
- **实现**：
  - `core/sshconn/client.go`：新增 `ExecContext`（非交互 exec 通道，独立捕获 stdout/stderr、输出截断保护与上下文取消 SIGTERM）。
  - `core/ai`：新增 `agent.go`（OpenAI SSE 流式解析、`reasoning_content` / `<think>` 思考耗时解析、多轮 `tools`/`tool_calls` Agent 循环、`stream_options` 兼容回退）与 `markdown.go`（区块/行内 Markdown 及 GFM 表格解析）。
  - 应用层（`aiagent.go`、`aipanel.go`、`settings.go`）：新增 `host_info`、`terminal_read`、`ssh_exec`、`sftp_list`、`sftp_read`、`terminal_insert` 工具集；右侧可拖曳改宽停靠抽屉（`⌘I` / `Ctrl+Shift+I` 切换显隐并保留会话）；支持 DeepSeek / OpenAI / 通义千问 / Kimi / Ollama 多配置管理与即时切换。
- **验收**：单元测试（`core/ai/agent_test.go`、`core/ai/markdown_test.go`、`core/sshconn/sshconn_test.go`）与真实 SSH Agent 界面流程测试（`aipanel_test.go`）全覆盖。

---

## 高频功能与交互体验增强（已完成：`feat/ux-and-platform-expansion`）

- **SSH 公钥一键部署（ssh-copy-id）**：`core/sshconn/copyid.go` 校验并幂等写入远程 `~/.ssh/authorized_keys`（含 `0700`/`0600` 权限处理），在主机右键菜单（“部署公钥到服务器”）和密钥面板（“部署到主机”）双向触达。
- **主机连通性与延迟异步探测**：`hostactions.go` 与 `sshconn.Probe` 启动及手动一键触发并发探测（信号量限流 6，串口检测可用设备；SSH 校验服务端 `SSH-` 版本横幅并穿透配置的代理隧道，避免 Surge/TUN 本地 TCP 假阳性），侧栏主机图标反馈（不可达置灰、可达轻微呼吸）与悬停 Tooltip 实时反馈，右侧绿点专用于表示已打开会话；支持菜单单独检查、命令面板触发、编辑后自动清缓存与退出/锁定安全取消。支持多次双击主机打开多个同名标签页。
- **终端选中自动复制与右键行为**：设置面板“终端”页增加“选中文本时自动复制到剪贴板”与“右键点击行为（右键菜单 / 直接粘贴 / 有选中则复制否则粘贴）”，随保险库同步并实时作用于活动终端。
- **标签页顺序调整与切换快捷键**：在已有拖拽调整基础上补充菜单（“左移标签页”/“右移标签页”）、命令面板及快捷键（`⌘[`/`⌘]` 切换，`⌘⌥[`/`⌘⌥]` 移动，非 macOS 用 `Ctrl+Shift`）。
- **SFTP 目录书签与路径点击直达**：双栏文件抽屉本地与远程标题栏点击转为可编辑输入框（回车跳转、`Esc` 取消）；远程栏支持收藏目录书签进保险库（编辑主机保留书签）并支持快速跳转与删除。
- **登录后自动执行脚本（Logon Script）**：主机配置支持多行初始化脚本，SSH 交互终端就绪（首段输出或短兜底定时器）后自动执行一次。
- **主机多标签筛选与表单/交互体验全面打磨**：
  - 主机支持多标签（`Tags`）编辑与侧栏 `#tag` 胶囊一键筛选及搜索匹配；
  - 主机表单提供已有分组胶囊点选、生产模式清晰说明文字、跳板机与代理丰富信息展示（地址/协议端口）与可视化跳板链路预览、以及表单内直接从文件导入私钥（无口令直接选上、带口令联动密钥面板后自动回填）；
  - 修复空状态（0 标签页）下按 `⌘W`/`Ctrl+Shift+W` 透传导致误关窗口的缺陷；
  - 主机右键菜单补充“向右分屏打开”“向下分屏打开”“仅打开 SFTP”“复制 SSH 命令”；
  - 终端窗格标题栏新增一键 AI 报错分析图标按钮与 `⌘E` / `Ctrl+Shift+E` 快捷键。

## SFTP 双栏、编辑器与高频工作流打磨（`feat/ux-and-sftp-polish`）

- **双栏 SFTP 与内置编辑器完善（`dualpane.go`、`files.go`、`editor.go`、`sheets.go`、`core/sshconn/sftp.go`）**：
  - 支持本地/远程对称筛选、隐藏 `.` 文件开关与按名称/大小/修改时间升降序排序，行内可选展示紧凑修改时间，常用本地目录快捷跳转（主目录/下载/桌面/文稿/当前终端目录），远程目录固定开关（暂停跟随终端 OSC 7）及“在终端进入此目录”；
  - 支持本地与远程新建空文件（`O_EXCL` / `SFTP O_CREATE|O_EXCL` 防覆盖）、本地与远程目录安全递归删除（不跟随符号链接）、拖放下载同名普通文件弹出覆盖确认（取消为默认按钮）；
  - 重构本地/远程文件行交互布局消除按钮嵌套并补齐行尾更多菜单；支持双击本地/远程普通文件直接打开内置 UTF-8 文本编辑器；新增本地文件原子写回（`CreateTemp` + `Chmod` + `Rename`）与冲突检测，编辑器底部增加行数/字节/换行符（LF/CRLF/混合）状态栏。
- **主机表单、侧栏导航与快捷键（`hostform.go`、`hostorder.go`、`view.go`、`palette.go`、`app.go`）**：
  - 主机表单支持 `AuthAuto` 下选填密码并复用统一拨号配置函数，新增表单内“测试连接”（SSH/Telnet/串口）并让位给指纹/口令/多步验证浮层，锁定或关闭表单安全取消探测并清空敏感字段；
  - 侧栏主行展示 `#tag` 芯片（最多 3 个 + `+N`），折叠分组展示在线绿点与主机数；窗格标题栏显示可点击活跃端口转发徽章，服务器监控悬浮卡补齐 CPU/内存/磁盘 3px 进度条，探测动作换用 `radar` 图标；
  - 新增 `⌘T`（新建本地终端）、`⌘N`（添加主机）、`⌘1`–`⌘9`（切换第 1–8 或末尾标签页）以及 `⌘⌥←`/`→`（分屏窗格焦点切换，含命令面板入口；非 macOS 使用 `Ctrl+Shift`）。
- **代码片段与保险库加密备份/恢复（`snippet.go`、`settings.go`、`dialogs.go`）**：
  - 代码片段支持 `{{变量名=默认值}}` 语法自动预填发送表单，列表顶部新增名称/正文实时过滤与清空按钮；
  - 设置“安全”页新增“加密备份与恢复”：要求先设主密码后以 `0o600` 原子导出完整 `vault.json` 副本；导入时按保险库状态分流为“空库直接接管（`Adopt`）”“同源保险库 HLC 合并（`Merge`）”或“跨保险库输入原主密码后台 Argon2id 解锁后按记录合并缺失项目（自动处理重名与秘密保护）”。

---

## A3 · AI Agent 极致化升级（`feat/A3-ai-excellence`）

- **安全与沙箱加固**：
  - `core/ai/safety.go`、`sanitize.go`、`redact.go`：AST Fail-Closed 门控、Windows 命令行规则、敏感路径读保护、Serval 配置/保险库硬阻断、ANSI/Bidi 剥离与 `<untrusted_tool_output>` 沙箱包裹、JWT/云厂商密钥扩展脱敏、429/5xx 指数退避重试与 Windows Job Object 进程树清理。
- **交互、界面与原生联动**：
  - `aipanel.go`、`aiinline.go`、`core/ai/markdown.go`：审批卡片快捷键（`Esc`/`E`/`⌘Enter`）与拒绝补充反馈、Unified Diff `+N/-M` 行号/高亮/放大审阅与一键回滚、只读工具组折叠、完整输出/审计弹窗、全局待批红点与上下文仪表盘 `/compact`、输入历史与排队、对话分支（Fork）/置顶/检索/导出 Markdown、终端行内快捷 AI（`⌘⇧I`）、编辑器审查与监控面板联动，以及中英双语国际化。
- **能力生态与可控性**：
  - `aiagent_jobs.go`、`aiagent_tools.go`、`aiaudit.go`、`core/aimcp/`、`aimcp.go`：后台长任务（`exec_start`/`exec_poll`/`exec_stop`）、文件检索查找（`sftp_grep`/`sftp_find`）、端口转发工具（`forward_list`/`forward_create`）、多机协同金丝雀批量执行（`sessions_list`/`session_read`/`multi_host_exec`）、主机级 AI 策略（`readonly`/`disabled`/`local_only`）与运维备注、全局规则与自定义正则/斜杠剧本、模型代理/自定义 Header/推理强度/多模态图片附件、操作审计日志与双向 MCP Server/Client。
- **生产排障 P0 安全边界与 P1 值班交互**：
  - 固定分屏窗格 `paneID` 与同窗格 `⌘E` 来源绑定、唯一出站口统一脱敏与外发内容预览、运行中实时权限同步/编辑命令重检/人工接管、跨服务商历史隔离与最小系统拓扑；
  - 标题栏直接显示 `窗格 #N` 与实时权限胶囊、首次引导（本地 Ollama / 云端服务商）、三项能力探测（对话/流式/工具）与纯聊天降级、断连写操作“结果未知”隔离重试与 `/diff-hosts` 多机只读对比。
- **四层防 OOM 与只读资源炸弹护栏**：
  - 远端透明资源沙箱（`timeout -k 3` + `ionice -c 3` + `nice -n 19` + 文本扫描工具 `ulimit -v`）与 `ExecContextStream` 输出洪水早停；无边界扫描软拦截打回给 AI 自修正（不打扰用户）、STW 调试工具高危拦截，以及高内存/高磁盘监控动态刹车。

---

## MyGo 升级与首页体验（已完成，`feat/mygo-ux`）

- 升级至 MyGo `v1.0.0-beta.11`，主机、代理、转发的地址和端口字段使用原生键盘提示。命令面板和标签栏只滚动最近的容器，工作区小型加载指示器以 30 帧每秒绘制。
- 首页提供添加主机、本地终端、命令面板和最近连接。窄窗长地址与滚动访问最后一行分别由 `TestHomeRecentFitsNarrowWindow`、`TestHomeActionsAndRecentScroll` 覆盖。实机截图见[浅色](screenshots/welcome.png)和[深色](screenshots/welcome-dark.png)。
- AI 消息随输出和窗口尺寸变化跟随底部，回看时保留位置。缩窗、上翻、回到底部和历史列表返回由 `TestAIStreamFollowsEndUntilScrolledAway` 覆盖。

## 配置面板与滚动条统一（已完成，`feat/mygo-ux`）

- 六个设置页和主机、密钥、代理、端口转发、片段配置共用分组与滚动样式。设置页标题、导航与操作区保持固定，短窗正文独立滚动。见[终端设置](screenshots/settings-terminal.png)与[已知主机](screenshots/settings-known.png)。
- `TestSettingsScrollAndChoiceGeometry` 验证滚动条避让、选项占宽和方向键，`TestKnownHostFilterAndScrollGutter` 验证筛选、滚动和删除按钮位置，`TestConfigEditorsShortWindow` 覆盖 760×420 表单，`TestSettingsDisclosureRevealsContent` 和 `TestMCPSettingsFixedPortApply` 验证展开后的端口操作。

## 明暗主题与操作控件（已完成，`feat/mygo-ux`）

- 统一窗口、侧栏、标签、工作区、配置浮层和按钮的明暗配色，终端、文件与 AI 抽屉共用标题栏底色。保留用户指定的终端主题、生产环境红色警示与离线灰度。见[浅色首页](screenshots/welcome.png)、[深色首页](screenshots/welcome-dark.png)与[工作区](screenshots/workspace.png)。
- `TestActionAndSidebarContrast` 覆盖主按钮状态与侧栏对比度，`TestHostHealthProbeAndCancel` 验证离线主机图标，`TestHomeDoesNotScrollWhenContentFits` 与 `TestHomeActionsAndRecentScroll` 分别检查普通窗口和小窗口的滚动行为。

## 搜索与会话操作（已完成，`feat/mygo-ux`）

- `TestHostSearchScopesAndLongNames`、`TestSidebarKeyboardAndFilterIsolation` 和 `TestScopedPaletteHandoffAndEdit` 验证侧栏和[命令面板](screenshots/palette.png)的组合过滤、键盘导航、条件接续和直接编辑。
- `TestPaletteSessionSwitchAndEscape`、`TestSessionPickerKeepsSearchInPlace` 验证同名会话定位、面板键盘操作和窄窗口下的搜索框位置。
- `TestHostMoveUndoPreservesEdits` 与 `TestInteractionUndoRefusesChangedOrder` 验证跨组移动和撤销冲突。焦点与快捷键由 `TestInteractionDrawerFocusAndFilters`、`TestPaletteSettingsDestinationFocus` 和 `TestInteractionShortcutPlatforms` 覆盖。

## 一体式折叠配置（已完成，`feat/mygo-ux`）

- 统一 AI 安全规则、MCP、提供商高级选项、主机高级设置、串口参数和同步配置步骤。见[浅色](screenshots/settings-mcp.png)和[深色](screenshots/settings-mcp-dark.png)。
- `TestConfigDisclosureKeepsDraftAndHeader`、`TestConfigDisclosureShortWindowNavigation` 覆盖草稿、键盘切换与多组独立开合。`TestDisclosureCanCollapseAfterScrolling`、`TestDisclosureKeyboardRevealsFirstField` 和 `TestSerialDisclosureControlSpacing` 验证吸顶收起、输入焦点避让与列间距。

## v0.14 迭代计划

按顺序逐个在独立分支开发与验收：**`W1` → `K1` → `P7` → `T8`**。

### W1 工作区模板（M，已完成：`feat/W1-workspaces`）

- **范围**：保险库新增跨设备同步记录类型 `workspace`（无秘密、不强制加密）；支持一键“保存当前窗口为工作区”（采集本机终端与已保存主机的全部标签、分屏树与激活标签，忽略临时连接并提示）、手工新建/编辑/排序/删减标签与预设分屏（单窗格 / 左右分屏 / 上下分屏 / 四宫格 2×2）、从当前窗口更新布局、删除确认；支持一键启动（默认追加标签打开、可选替换当前窗口并二次确认、同主机多标签并行拨号、本地终端分屏恢复、可选自动展开监控栏、缺失主机跳过并提示）。
- **涉及**：`core/hosts/workspace.go`、`workspace.go`、`workspace_view.go`、`library.go`、`app.go`、`app_connect.go`、`app_terminal.go`、`settings_backup.go`、`components.go`、`view.go`、`view_sidebar.go`、`view_workspace.go`、`palette.go`、`locales/`。
- **验收**：`core/hosts/workspace_test.go`、`workspace_test.go`、`TestEnglishCatalogPagesRender` 覆盖模型校验、采集落盘与合并、追加/替换启动、缺失主机与临时标签提示、CRUD 与命令面板、锁库清空、200px 窄侧栏工具栏无越界与英文渲染。

### K1 内置 SSH Agent（M–L，已完成：`feat/K1-ssh-agent`）

- **范围**：基于 `golang.org/x/crypto/ssh/agent`（零新外部依赖），保险库解锁后可选启动本机 Unix socket / Windows Named Pipe（仅当前用户 ACL 且拒绝远程 SMB 客户端）向 `git`、`rsync`、`ansible`、`terraform`、VS Code 等提供允许对外暴露的保险库私钥与 `-cert.pub` 证书；支持按密钥开关、签名审批策略（免确认 / 弹窗审批，默认拒绝）、内存审计日志、锁库即清空撤销，并可选透传系统 `ssh-agent`（兼容 FIDO2 `sk-*` 硬件密钥，不引入 `libfido2` / CGO）；同时通过 `sshconn.Config.Agent` 支持跨平台内存 Agent 认证与转发。
- **涉及**：`core/keys/keys.go`、`core/sshagent/`、`core/sshconn/client.go`、`sshagent.go`、`sshagent_view.go`、`settings.go`、`keyspanel_view.go`、`app.go`、`app_connect.go`、`library.go`、`sync.go`、`bootstrap.go`、`view.go`、`palette.go`、`locales/`。
- **验收**：`core/keys/keys_test.go`、`core/sshagent/agent_test.go`、`core/sshagent/agent_unix_test.go`、`core/sshconn/agent_forward_test.go`、`sshagent_test.go`、`TestEnglishCatalogPagesRender` 覆盖 RSA SHA-256/512、证书与基础公钥、未保存口令跳过、锁库撤销、审批允许/拒绝与并发锁库/关闭取消、上游透传与符号链接自循环防护、残留套接字清理与占用保护、Windows Named Pipe 无 CGO 编译与英文渲染。
- **依赖**：无（W1 验收后再开分支）。

### P7 双栏 SFTP 进阶（L，已完成：`feat/P7-sftp-advanced`）

- **范围**：文件列表多选（`⌘`/`Ctrl` 点选、`Shift` 连选、全选切换与底部紧凑图标批量操作栏，避免列表抖动与窄栏溢出）批量上传/下载/删除/改权限；单文件大传输断点续传（`.part` / `.serval-part-*` 源大小与 mtime 校验、优雅 `pauseCtx` 排空截断无空洞、硬取消与移除清理）及暂停/继续（含浮层队列防自动隐藏与失败续传）；左侧栏可选切换为另一台已连接 SSH 会话（同名标签序号消歧、关闭对端自动回退），实现 Server-to-Server 流式直传（单文件/递归文件夹/双向批量、同名覆盖确认、零本地磁盘落盘）。
- **涉及**：`core/sshconn/sftp_resume.go`、`core/sshconn/sftp_s2s.go`、`design/icons/pause.svg`、`design/icons/play.svg`、`app.go`、`files.go`、`files_batch.go`、`dualpane.go`、`view_files.go`、`sheets.go`、`view.go`、`locales/`。
- **验收**：`core/sshconn/sftp_advanced_test.go`、`sftp_advanced_test.go`、`TestEnglishDualPaneSFTPRender` 覆盖断点续传 SHA-256 校验、源变化重启、硬取消与移除清理、多选与底部无偏移批量上传/下载（无 N² 重复）/改权限/取消与确认删除、下载与上传暂停续传及浮层防隐藏、双 `devsshd` 跨主机单文件/覆盖确认/文件夹/反向批量直传与零本地落盘、关闭对端回退本地栏及英文渲染。
- **依赖**：P5（已完成）。

### T8 本地终端 Profile、分组批量执行与单主机主题（M，已完成：`feat/T8-local-profile-batch-theme`）

- **范围**：
  - 基于 MyGo `terminal.Options` 原生 `Command`/`Dir`/`Env` 配置本机终端 Profile（指定 Shell 如 `zsh`/`bash`/`fish`/`pwsh`/`nu`/WSL/Git Bash/CMD、默认工作目录与环境变量，存本机 `device.json`，支持默认 Profile、标签栏下拉/右键、`+` 子菜单、命令面板及拆分/复制/重连保留）；
  - 按主机分组/标签批量执行已有代码片段（并发 `ExecContext` 最多 4 路并发，复用已连接 SSH 会话，汇总各主机退出码与输出，零 Token，含生产机强制 `AlertDialog` 二次确认与重试/复制汇总/锁库清空）；
  - 单主机可选手动覆盖终端配色主题（`hosts.Host.TerminalTheme`，编辑即时生效且随保险库同步，生产机不默认强制变红）。
- **涉及**：`core/hosts/hosts.go`、`localprofile.go`、`batch_exec.go`、`batch_exec_view.go`、`app.go`、`app_terminal.go`、`library.go`、`dialogs.go`、`hostform.go`、`hostform_view.go`、`settings.go`、`view.go`、`view_sidebar.go`、`view_workspace.go`、`snippet.go`、`palette.go`、`locales/`。
- **验收**：`core/hosts/hosts_test.go`（`TestHostTerminalThemeJSON`）、`settings_test.go`（`TestTerminalThemePresetsExist`）、`main_test.go`（`TestSystemDialogsAreWired`）、`t8_test.go`（`TestPerHostTerminalThemeOverride`、`TestLocalProfileCommandAndEnvParsing`、`TestLocalTerminalProfilesLifecycleAndLaunch`、`TestBatchSnippetExecByGroupTagAndProdConfirm`）、`i18n_test.go`（`TestEnglishT8PagesRender`）。
- **依赖**：T1、T6（均已完成）。

## v0.15 迭代（分支 `feat/v0.15-next`，待桌面端 `tools/e2e` 与截图验收）

按三大方向实现 10 项功能（无新增外部依赖，全部纯 Go + MyGo `v1.0.0-beta.16` 原生能力）：

- **T9 后台命令通知、OSC 133 提示符跳转与复制最后命令输出**：长命令完成（默认 ≥10s）、AI 审批等待、BEL 及 OSC 9/777 原生通知（点击直达标签与窗格）、标签未读徽章、`⌘↑/↓` / `Ctrl+Shift+↑/↓` 提示符跳转与复制上一条命令输出（`notify.go`、`notify_test.go`）。
- **F10 系统托盘、全局热键与关窗常驻**：菜单栏/托盘快速连接与活跃 `-L` 转发操作（锁库严格隐藏主机/会话/转发信息）、可配置全局唤起热键（失败回滚恢复旧热键）、关窗常驻后台保留会话与转发（默认开启，可在设置关闭。Linux 最小化以保留窗口列表入口，Windows 和 Linux 托盘创建失败时正常关窗。托盘和热键独立初始化；`tray.go`、`tray_test.go`）。
- **T10 生产终端只读锁**：窗格顶栏徽章开关、`⌘L` / `Ctrl+Shift+L`、单主机 `ReadOnlyOnConnect` 与全局 `ProdReadOnlyOnConnect`；在 `OnKey`、`OnPaste`、`zmodemConn.Write`（放行终端 DSR 等查询应答）、代码片段/AI 填入、`cdTerminal` 与广播处统一拦截（`readonly.go`、`readonly_test.go`）。
- **P8 双栏 SFTP 对比、DiffView、打包解压与属性**：双栏目录差异徽章/仅看差异/单向同步、基于 `ui/editor.DiffView` 的文本对比浮层、远程 `.tar.gz`/`.zip` 打包（支持多选）与打包下载、安全解压、文件/目录属性详情（含八进制/符号权限、属主 UID/GID、符号链接目标与远端 `du -sh`）（`core/sshconn/{dirdiff,archive,stat}.go`、`sftp_{compare,diff,archive,props}.go`）。
- **T11 服务器监控下钻**：按需打开的玻璃弹窗提供固定表头、分栏排序、筛选计数和虚拟滚动。进程快照最多 512 KiB，截断时提示。展示进程（带二次确认与生产警告的 `TERM`/`KILL`）、监听 TCP 端口（一键 `-L` 转发避让特权/冲突端口与打开浏览器）、Systemd 服务与最近 `journalctl` 日志；关闭时零轮询（`core/engine/monitor_detail.go`、`monitor_detail.go`）。
- **N3 一键在浏览器打开本地端口转发**：`forwardpanel.go` 活跃 `-L` 行按钮、窗格 `paneTunnels` 徽章右键菜单与托盘活跃转发子菜单直达 `http(s)://127.0.0.1:<port>`。
- **C9 Tailscale 节点自动发现**：调用本机 `tailscale status --json`（macOS 回退应用包路径），支持仅在线/关键词筛选、自定义 SSH 用户名、一键 SSH 连接与预填 `Tailscale` 分组保存为主机（`core/engine/tailscale.go`、`tailscale.go`）。
- **C10 远程容器快捷进入（Docker / Podman）**：基于 `sshconn.Client.OpenCommandContext`（PTY+命令）与共享 `*sshconn.Client` 引用安全（任一顺序关闭父/子标签均不误关仍在使用的连接），SSH 建连后探测一次，监控开启时最多每分钟探测一次。检测到容器后，在窗格顶栏和监控内显示运行数与总数。支持按名称、镜像和状态排序，筛选、复制 ID、新标签进入、分屏进入与刷新最近 100 行日志。启动、停止、重启需确认，生产环境额外提示，只读窗格禁止启停与重启（`core/engine/containers.go`、`containers.go`）。
- **T12 终端会话录制与内置回放（`.cast` v2）**：新增纯 Go `core/cast`（`0600` 权限、20 MB 上限），支持远程会话录制（顶栏红点停止按钮、全路径收尾清理）与内置回放器（`playbackConn` + `term.Feed`，播放/暂停、1x/2x/4x、-5s/+5s/重播与进度条）（`core/cast/`、`castrec.go`、`castplay.go`）。
- **T13 跨主机脱敏命令历史与一键存为片段**：`⌘R` / `Ctrl+Shift+R` 检索（支持全部/当前主机、`↑↓` 选择、`Enter` 仅插入不执行且尊重只读锁）、一键存为代码片段、单条删除与二次确认清空；内置三重防密码回显守卫（备用屏跳过、提示行检查、非空闲无回显跳过）+ 空格开头跳过 + `ai.RedactSecretsWithCustom` 脱敏，仅在保险库 `Unlocked` 时防抖加密落盘并同步（`core/engine/cmdhistory.go`、`cmdhistory.go`）。

---

## 需决策（暂不排期）

| 事项 | 说明 |
|---|---|
| Mosh | 移动网络下抗漫游弱网，需远端预装 mosh-server 与 UDP 端口放行，暂不排期 |

## 待整理

做任务时发现、但不属于当前任务的问题，记在这里（写明发现时间、现象、相关文件）。

- 一次真实窗口测试中“向右拆分”出现了 4 个窗格，未能复现；已在 `app.go` 加固异步目标捕获、重连态/连接变更中止、`replace` 空指针与失败回滚，并在 `view.go`、`palette.go`、`hostactions.go` 全部入口补齐 `!reconnecting && !splitting` 防护，补充 `TestSplitShortcutSingleTriggerWithTerminalFocused` 与 `TestSplitPreservesTargetAndAbortsOnReconnect` 回归测试（持续观察是否再现）。
