# Pier

个人自用的 SSH 客户端（对标 Termius），用 [MyGo](https://mygo.run/docs) 原生 UI 编写，纯 Go、无 WebView、无 cgo。

需求与路线图见 [docs/PRD.md](docs/PRD.md)。

## 基础 SSH 功能

- 主机增删改查、搜索（SQLite，`~/Library/Application Support/Pier/hosts.db`）
- 主机认证可选密码、私钥（含口令）或 SSH Agent。密码与口令存 macOS 钥匙串；显式选择 SSH Agent 时，通过本机 `SSH_AUTH_SOCK` 请求签名。
- 多标签 SSH 终端（Ghostty 终端内核），窗口大小同步、断线提示与重连、keep-alive
- known_hosts 首次信任并写入 `~/.ssh/known_hosts`，指纹变化拒绝连接

## 日用与进阶功能

- SSH 和 macOS／Linux 本地终端均可点击 Log… 记录后续输出。输入新的 `.cast` 路径可录制带时间和窗口尺寸变化的 asciicast v2 文件，用 `asciinema play 文件名.cast` 回放。其他路径追加原始输出（含 ANSI 控制序列）。记录内容包含终端回显的文字。Stop log、关闭标签或会话结束都会停止记录。
- SSH 标签页的 SFTP 提供本地／远端双栏浏览、带进度的文件上传和下载。可拖入文件，也可在终端粘贴 Finder 复制的文件，目标为当前 SFTP 目录（初次使用为远端登录目录）。同名文件会询问是否替换。远端 UTF-8 文本可在内置编辑器中打开，单文件上限为 2 MiB；覆盖远端文件需要服务端支持 POSIX rename。
- Settings → Folder sync… 支持手动同步。各设备选择同一个共享目录（例如 iCloud Drive 中专用的文件夹），输入相同的同步密码，点击 Sync now。等目录服务将文件下载到另一台设备后，再在那台设备同步。iCloud Drive 中可为此文件夹选择“保留下载”。每台设备维护自己的加密快照；同一条记录按修改时间合并，同时修改时用设备 ID 决定，删除也会传播。跨记录冲突（例如离线修改后引用了已删除的身份）会中止本次合并，可修正配置后再同步。应用记住上次成功使用的目录，每次同步需重新输入密码。同步包括钥匙串中托管的密钥和密码；通过路径引用的私钥文件需要另行迁移。
- Backups 可导出和恢复带密码的 `.pierbackup` 文件。备份用 Argon2id 派生密钥并由 secretbox 加密，包含主机、分组、片段、转发规则、连接统计和钥匙串中的凭据。密钥库中的私钥随备份迁移；按文件路径配置的私钥需要自行迁移。恢复会补回缺失或已删除的记录，保留同一 ID 的现有记录。
- 已连接的 SSH 标签页可打开 Port forwards：Local 对应 `-L`，Remote 对应 `-R`，Dynamic 对应 SOCKS5 `-D`。面板显示实际监听地址及错误。已保存主机的规则可随连接自动启动，临时主机的规则仅用于当前标签。
- Keys & identities 可从文件或直接粘贴导入 Ed25519、RSA、ECDSA 私钥，支持生成 Ed25519、RSA（2048／4096）、ECDSA（P-256／P-384）密钥对，并可为密钥关联 OpenSSH 证书（`*-cert.pub`）。私钥与共享密码保存在系统钥匙串中，支持导出 `0600` 私钥文件、复制私钥 PEM 及查看／复制已保存的身份密码。可在密钥库中直接选择任意已保存主机或已连接会话推送公钥（Install…），并支持安装后自动将该主机切换为密钥认证。主机可启用 SSH Agent 转发（`-A`），将密钥库中的私钥（只读）或本机 `SSH_AUTH_SOCK` 转发至远端会话。
- 主机可设置多个逗号分隔的标签和一种标记颜色。侧栏搜索支持标签；侧栏与详情中的主机图标显示标记颜色。标签和颜色随加密备份恢复。
- Groups 支持嵌套分组。每台主机可继承最近一级分组设置的用户名、钥匙串凭据（密钥或身份）／私钥路径、多步跳板链和默认网络代理，也可单独覆盖。侧栏可按组路径搜索。
- 首页展示最近连接的主机，主机详情显示成功连接次数和上次连接时间。
- Settings → App lock… 可设置本机的主密码。启用后，每次启动都需要解锁；按 ⌘⇧L 或在命令面板选择 Lock app 可立即锁定窗口。支持 Touch ID 的 Mac 可在设置主密码时勾选 Allow Touch ID。关闭应用锁需要当前主密码。锁屏期间已建立的 SSH 会话继续运行。
- Settings（⌘,）支持 Ghostty 主题、字体、字号、光标、本地 shell 和 SSH 心跳间隔。主题与字体立即作用于已有终端，其余选项在新会话生效。
- SSH 异常断线后在原标签重连，连续网络失败时按 1、2、4、8 秒退避，可停止重试。正常退出 shell 后保留终端输出。
- 按 ⌘K 选择 Broadcast input，勾选至少两个已连接的终端。底部输入栏显示接收会话；Send text 发送文本，回车或 Send line 追加回车。关闭或重连目标会话后，须重新选择才能继续发送。
- 在终端标签上右键，或按 ⌘K，选择 Split right（左右分屏）或 Split below（上下分屏），即可为同一主机或本地 shell 新建独立会话。要并排查看两个已打开的会话，右键另一个标签并选 Split with current tab。拖动分隔线调整大小；Unsplit 将两边恢复为独立标签。
- 在侧栏打开 Snippets 可保存、编辑和删除常用命令，在当前终端点击 Run 即可执行。片段里的 `{{name}}` 会在运行前要求填写，同名变量只需输入一次。打开多个会话后，Run in… 可勾选目标标签；变量填写一次，命令分别发送到各个选中的会话。
- 侧栏点击 “Local shell” 可打开本机登录 shell。SSH 和本地标签均支持 ⌘F 搜索终端输出，包含滚动历史。
- Proxies（网络代理）可保存并复用 SOCKS5（支持 RFC 1929 账号密码鉴权）和 HTTP CONNECT（支持 Basic 鉴权）代理，代理密码安全保存在系统钥匙串并随加密备份与目录同步迁移。主机与分组均可引用命名代理或填写自定义 `socks5://`／`http://` 地址；配置跳板链时默认作为首跳代理，勾选跳板内网代理（Mid-chain）则穿过跳板机内网代理连接目标主机。
- 跳板机链（Host Chaining / ProxyJump）：支持直接在目标主机或分组上按顺序编排多步跳板链（`[跳板 A, 跳板 B]` → 目标，无需改动中间主机自身的配置），也兼容逐跳串联；每跳用各自的认证与代理，自动防环。连接期间显示当前跳数和端点，测速（Ping）支持穿透完整跳板与代理链路验证目标主机可达性。
- 支持 SSH 键盘交互认证，可按目标主机或跳板机的提示输入一次性验证码。
- 首次连接在标签页内显示主机指纹（SHA256）请你确认，确认后才写入 known_hosts；跳板机每一跳分别确认。指纹变化时醒目告警并拒绝连接
- 从 `~/.ssh/config` 导入：侧栏 ⬇ 按钮。支持 Host / HostName / User / Port / IdentityFile / ProxyJump / Include，已存在的主机和用 ProxyCommand 的主机默认不勾选

快速连接（⌘T）支持已保存的主机名称和 `user@host:port`（IPv6 用 `user@[地址]:port`）。新地址仅用于当前会话，需要密码时在标签页内输入。按 ⌘K 可搜索命令或切换到已打开的标签。

快捷键：⌘N 新建主机，⌘W 关闭标签，⌘1…9 切换标签，⌘⇧[ / ⌘⇧] 前后切换。
侧栏主机：单击选中，双击连接，右键可编辑、复制或删除。Duplicate… 可指定副本名称，复制连接配置和转发规则，并重新累计连接次数。右键选择 Delete multiple… 可从当前筛选结果中勾选主机，确认后批量删除。在侧栏把主机拖到同组另一台主机上即可调整顺序，重启后保留。

## 开发

```sh
go tool mygo dev     # 开发模式（热重载）
go test ./...        # 测试（含内置 SSH 服务器的集成测试）
go test -tags e2e ./tools/devsshd  # macOS 真实 SSH 终端，验证 top、Vim 和窗口尺寸
go test -tags e2e -run TestMacKeychainLargePrivateKey ./internal/store  # macOS 登录钥匙串与 RSA-4096 备份恢复
go tool mygo build   # 打包 .app + .dmg 到 build/

# 本地测试用 SSH 服务器（只监听回环地址，也可当跳板机）
go run ./tools/devsshd -addr 127.0.0.1:2222 -password test
```

## macOS 自动更新发布

发布工作流从运行它的 GitHub 仓库读取 Releases 地址，分别为 Apple Silicon 和 Intel 构建安装包和签名更新。首次发布前，用 `go tool mygo keygen` 生成更新签名密钥；已有发布密钥时沿用原密钥。将公钥文件的内容保存为仓库 Actions 变量 `MYGO_UPDATER_PUBLIC_KEY`，将私钥内容保存为 Actions 密钥 `MYGO_UPDATER_PRIVATE_KEY`。私钥需另外备份。

当仓库中已有与 `mygo.json` 版本匹配的标签（如 `v0.1.0`），可运行 `gh workflow run release.yml --ref v0.1.0` 构建该版本。工作流将安装包、更新归档和清单上传到该标签的草稿 Release。检查资产后发布草稿，从已配置相同仓库和公钥的旧版本打开命令面板，选择 **Check for updates** 即可更新。首次使用请从 Release 安装。默认开发构建不绑定发布仓库。
