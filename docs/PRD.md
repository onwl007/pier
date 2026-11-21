# MyGoTerm 需求文档（PRD）

> 一个用 [MyGo](https://mygo.run/docs) 原生 UI（纯 Go 绘制，无 WebView）编写的个人 SSH 客户端，
> 对标 Termius，把 Termius 的付费功能（链式代理 / 多端 / 同步等）自己实现，供个人使用。

- 版本：v0.1（草案）
- 日期：2026-11-16
- 优先平台：macOS 13+（arm64 / amd64）；Linux、Windows 次之

---

## 1. 背景与目标

### 1.1 背景
Termius 体验好，但以下能力需订阅：
- 跳板机 / 链式代理（ProxyJump 多跳）
- 多设备（macOS + 手机）同时使用、数据云同步
- 端到端加密 Vault、SFTP、端口转发、Snippets 等高级功能

### 1.2 目标
1. 一个启动快、内存小、外观接近原生的 macOS SSH 管理器。
2. 覆盖日常 90% 的 SSH 使用场景：主机管理、多标签终端、密钥、跳板链、端口转发、SFTP。
3. 数据完全自控：本地 SQLite + 系统钥匙串；同步走自己的存储（iCloud Drive / WebDAV / S3 / Git），端到端加密。
4. 单人自用，无账号体系、无付费墙、无遥测。

### 1.3 非目标
- 团队协作、权限共享、审计。
- 自研云服务（同步只依赖用户自有的存储后端）。
- 首期不做 iOS/Android 原生 App（移动端见 §6 远期规划）。

---

## 2. 技术选型

| 领域 | 方案 | 说明 |
| --- | --- | --- |
| 应用框架 | `github.com/egoist/mygo` 原生 UI（package `ui`） | GPU 绘制（macOS Metal），无 cgo、无前端构建 |
| 终端渲染 | 官方插件 `plugins/terminal`（libghostty-vt） | `terminal.Options{Conn: session}` 直接接 SSH session；支持 256/真彩、Unicode、搜索、主题（内置 Ghostty 主题库）、复制粘贴 |
| SSH 协议 | `golang.org/x/crypto/ssh` + `ssh/agent` + `ssh/knownhosts` | 纯 Go；ProxyJump 通过 `client.Dial` 套娃实现 |
| 本地存储 | 官方插件 `plugins/sqlite` | Zig 编译的 SQLite native module，无 cgo |
| 敏感信息 | `mygo.Secrets`（macOS 登录钥匙串） | 密码、私钥口令、同步主密钥不落盘明文 |
| SFTP | `github.com/pkg/sftp` | 第二阶段 |
| 同步加密 | `golang.org/x/crypto/nacl/secretbox` + Argon2id | 主密码派生密钥，E2EE |
| 打包 | `go tool mygo build` | 产出 `.app` + `.dmg`，支持签名/公证/自动更新（`plugins/updater`） |

参考项目：[egoist/mygo-music](https://github.com/egoist/mygo-music) —— 借鉴其
- 目录组织：`main.go` 只调用 `internal/app.Run()`，UI 文件按 `ui_*.go` 拆分；
- 状态模型：一个 `app` 结构体持有全部状态，只在主线程读写，后台 goroutine 经 `post()`（`Window.Update`）回主线程；
- 窗口风格：`TitleBarHidden` + 侧栏 `Vibrancy`、`StateKey` 记忆窗口位置、单实例锁；
- 测试：`ui.NewTester` 按无障碍标签点击，测试行为而非文案。

---

## 3. 功能需求

优先级：**P0** = MVP 必须；**P1** = 第一个可日常使用版本；**P2** = 增强；**P3** = 远期。

### 3.1 主机管理（Hosts）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| H-1 | 新建 / 编辑 / 删除主机：名称、地址、端口、用户名、认证方式 | P0 |
| H-2 | 认证方式：密码、私钥文件（可带口令）、SSH Agent | P0（密码/私钥）P1（Agent） ✅ |
| H-3 | 主机列表侧栏，按名称搜索过滤 | P0 |
| H-4 | 分组（Group），组可嵌套，组级默认配置（用户名、密钥、跳板）被主机继承 | P1 ✅ |
| H-5 | 标签（Tags）与颜色标记 | P2 ✅ |
| H-6 | 从 `~/.ssh/config` 导入（Host / HostName / User / Port / IdentityFile / ProxyJump） | P1 ✅ |
| H-7 | 主机复制、批量删除、拖拽排序 | P2 ✅ |
| H-8 | 最近连接、连接次数统计 | P2 ✅ |

### 3.2 密钥与凭据（Keychain）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| K-1 | 密码保存到系统钥匙串，数据库只存引用 | P0 ✅（已用 macOS 登录钥匙串验证） |
| K-2 | 密钥库：导入私钥（ed25519 / rsa / ecdsa），命名复用 | P1 ✅ |
| K-3 | 生成新密钥对，复制公钥；一键 `ssh-copy-id` 到主机 | P2 ✅ |
| K-4 | 身份（Identity）= 用户名 + 密码/密钥，可被多台主机引用 | P1 ✅ |

### 3.3 终端（Terminal）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| T-1 | 双击主机打开 SSH 终端，PTY `xterm-256color`，窗口大小变化同步到远端（`WindowChange`） | P0 |
| T-2 | **多标签**：同时开多个会话，标签可切换/关闭，无数量限制 | P0 |
| T-3 | 连接状态：连接中 / 已连接 / 断开 / 错误信息，可一键重连 | P0 |
| T-4 | 本地终端标签（本机 shell） | P1 ✅ |
| T-5 | 分屏（水平 / 垂直 split） | P2 ✅ |
| T-6 | 终端主题（Ghostty 主题库）、字体、字号、光标样式设置 | P1 ✅ |
| T-7 | 终端内搜索（Cmd+F） | P1 ✅ |
| T-8 | Keep-alive、断线自动重连 | P1 ✅ |
| T-9 | 广播输入（一次输入发往多个会话） | P2 ✅ |
| T-10 | 会话日志记录到文件 | P3 ✅（SSH 和 macOS／Linux 本地终端，原始日志或可回放的 asciicast v2） |

### 3.4 首次连接与安全
| ID | 需求 | 优先级 |
| --- | --- | --- |
| S-1 | known_hosts 校验：首次连接弹窗显示指纹（SHA256）确认，写入 `~/.ssh/known_hosts`（或应用自有文件） | P0（自动信任并记录，弹窗确认 P1） ✅ |
| S-2 | 指纹变更时拒绝连接并醒目告警 | P1 ✅ |
| S-3 | 键盘交互认证（keyboard-interactive，含 2FA OTP） | P1 ✅ |
| S-4 | 应用锁（Touch ID / 主密码解锁） | P2 ✅ |

### 3.5 链式代理 / 跳板（Termius 付费功能）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| J-1 | 主机可指定一个**跳板主机**（引用已有主机），等价 `ProxyJump` | P1 ✅ |
| J-2 | **多跳链**：A → B → C → 目标，任意深度，环检测 | P1 ✅ |
| J-3 | 每一跳独立认证（复用各自主机配置） | P1 ✅ |
| J-4 | SOCKS5 / HTTP 代理作为第一跳 | P2 ✅ |
| J-5 | 连接链路可视化，显示卡在哪一跳 | P2 ✅ |

实现要点：`ssh.Dial` 第一跳 → `client.Dial("tcp", next)` 得到 `net.Conn` →
`ssh.NewClientConn(conn, next, cfg)` → `ssh.NewClient`，循环至目标。

### 3.6 端口转发（Port Forwarding）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| P-1 | 本地转发（-L） | P1 ✅ |
| P-2 | 远程转发（-R） | P2 ✅ |
| P-3 | 动态转发（-D，本地 SOCKS5） | P2 ✅ |
| P-4 | 转发规则保存、随主机自动启动、状态面板 | P2 ✅ |

### 3.7 SFTP
| ID | 需求 | 优先级 |
| --- | --- | --- |
| F-1 | 双栏文件浏览（本地 / 远端），上传下载，进度 | P2 ✅ |
| F-2 | 拖拽上传；终端粘贴文件自动上传（terminal `OnPaste`） | P2 ✅ |
| F-3 | 远端文件编辑（内置 `ui` code editor） | P3 ✅ |

### 3.8 Snippets（命令片段）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| N-1 | 保存常用命令，在终端中一键发送（`term.Send`） | P1 ✅ |
| N-2 | 变量占位符（`{{name}}`）运行前填写 | P2 ✅ |
| N-3 | 批量对多台主机执行 | P3 ✅ |

### 3.9 数据同步与多端（Termius 付费功能）
| ID | 需求 | 优先级 |
| --- | --- | --- |
| Y-1 | 导出 / 导入加密备份文件（主机、分组、片段、密钥） | P1 ✅ |
| Y-2 | 同步后端：iCloud Drive 目录 / WebDAV / S3 兼容存储 / 私有 Git 仓库，任选其一 | P2 ✅（共享目录 / iCloud Drive） |
| Y-3 | 端到端加密：Argon2id(主密码) → 密钥，secretbox 加密；后端只见密文 | P2 ✅ |
| Y-4 | 冲突处理：每条记录带 `updated_at` + 设备 ID，最后写入者胜，删除用墓碑 | P2 ✅ |
| Y-5 | 多设备同时在线不受限（本地应用，天然无限制） | P0（架构保证） |

### 3.10 设置与体验
| ID | 需求 | 优先级 |
| --- | --- | --- |
| U-1 | 深色 / 浅色跟随系统 | P0 |
| U-2 | 设置页：终端字体、主题、默认 shell、Keep-alive、同步配置 | P1 ✅ |
| U-3 | 快捷键：Cmd+T 新标签（快速连接）、Cmd+W 关闭、Cmd+1..9 切换、Cmd+K 命令面板 | P1 ✅ |
| U-4 | 快速连接：输入 `user@host:port` 直接连 | P1 ✅ |
| U-5 | 自动更新（`plugins/updater`，GitHub Releases） | P3（双架构签名打包已验证；arm64 已用本机 HTTPS 源验证发现、安装与重启；GitHub Releases 实际分发待验证） |

---

## 4. 数据模型（SQLite）

```sql
CREATE TABLE hosts (
  id          TEXT PRIMARY KEY,        -- UUID，便于跨设备同步
  label       TEXT NOT NULL,
  address     TEXT NOT NULL,
  port        INTEGER NOT NULL DEFAULT 22,
  username    TEXT NOT NULL DEFAULT '',
  auth_type   TEXT NOT NULL DEFAULT 'password', -- password | key | agent
  key_path    TEXT NOT NULL DEFAULT '',          -- P0：私钥文件路径；P1 起改为 key_id
  jump_id     TEXT,                    -- P1：跳板主机 id（链式代理）
  group_id    TEXT,                    -- P1
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  deleted     INTEGER NOT NULL DEFAULT 0 -- 同步墓碑
);
-- P1+: groups, keys, identities, snippets, forwards, settings
```

主机的密码或私钥口令由 `host_secret_refs` 关联钥匙串条目，旧主机可沿用 `host:<id>:secret`。命名身份和密钥用 `credentials.secret_ref` 引用钥匙串。超过单项容量的命名凭据分项保存；更换凭据时先写新条目，提交引用后再清理旧条目。同步密码在每次手动同步时输入。

---

## 5. 架构

```
main.go                   → app.Run()
internal/app/             应用状态与 UI（ui_*.go），只在主线程改状态
  app.go                  app 结构体、Run、post()
  ui_main.go              整体布局：侧栏 + 标签栏 + 终端区
  ui_sidebar.go           主机列表、搜索
  ui_hostform.go          新建/编辑主机对话框
  ui_tabs.go              会话标签
internal/store/           SQLite 仓储 + 钥匙串封装
internal/sshx/            SSH 连接：认证、known_hosts、跳板链、session ↔ terminal.Conn 适配
docs/PRD.md               本文档
```

线程模型：SSH 拨号在 goroutine 中执行，结果通过 `win.Update` 回主线程；
终端 I/O 由 terminal 插件内部 goroutine 处理；`Conn` 实现 `Resize(cols, rows)`
调用 `session.WindowChange`。

---

## 6. 里程碑

| 里程碑 | 内容 | 范围 |
| --- | --- | --- |
| **M0 — MVP** | 主机增删改查（SQLite）、密码/私钥认证、密码进钥匙串、多标签 SSH 终端、窗口尺寸同步、连接状态与重连、known_hosts 自动记录 | H-1/2/3, K-1, T-1/2/3, S-1(简), Y-5, U-1 |
| M1 — 日用版 | 分组、`~/.ssh/config` 导入、Agent、跳板链、keyboard-interactive、本地终端、主题字体设置、搜索、Snippets、快捷键、加密备份 | P1 全部 |
| M2 — 进阶 | SFTP、端口转发全集、分屏、广播输入、同步后端 + E2EE、应用锁 | P2 |
| M3 — 远期 | 移动端（可评估：MyGo 原生 UI 编译到 WASM 作为 PWA，或单独 iOS 客户端读取同一份加密同步数据）、自动更新、会话录制 | P3 |

### 移动端可行性验证

当前版本用 `go tool mygo build -platform web` 可生成浏览器入口和 23.3 MB 的 WASM。在桌面 Chrome 加载该产物时，MyGo 能绘制锁屏，但钥匙串报错 `secrets: not supported on this platform`，数据库初始化也因缺少用户配置目录失败。作为 PWA 发布前，需要实现浏览器端的持久化与凭据保护，并验证 SSH 连接和终端渲染。此次验证未覆盖手机浏览器。

另一条路线是让 iOS 客户端从“文件”选择加密同步快照，验证密码后在设备上读取主机列表。这样可以先验证与桌面端的数据互通。当前开发机缺少 iPhoneOS SDK，iOS 路线尚未进行设备验证。

---

## 7. MVP 验收标准

1. `go tool mygo dev` 能启动应用，窗口左侧主机列表、右侧终端区。
2. 新建主机（密码或私钥）后重启应用仍在；密码不出现在 SQLite 文件里。
3. 双击/点击连接后终端可交互运行 `top`、`vim`，调整窗口大小时远端 `stty size` 随之变化。
4. 同时打开 ≥3 个会话标签，可切换、关闭；关闭标签会断开对应 SSH 连接。
5. 认证失败、网络不可达时，标签内显示错误并可重连。
6. 编辑、删除主机生效；搜索框能过滤列表。
