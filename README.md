# Pier

Pier 是一款使用 [MyGo](https://mygo.run/docs) 原生 UI 与 Ghostty 终端内核编写的 SSH 客户端，纯 Go 实现，无 WebView、无 cgo。

## 主要功能

- **主机与分组管理**：支持主机增删改查、标签与标记色、网格／列表视图切换、拖拽排序以及从 `~/.ssh/config` 导入；支持嵌套分组，主机可继承分组的默认用户名、钥匙串凭据、多步跳板链与网络代理。
- **密钥与安全**：支持密码、私钥（Ed25519 / RSA / ECDSA，可导入、粘贴、生成及关联 OpenSSH 证书）和 SSH Agent（含 `-A` Agent 转发）；支持向远端主机一键安装公钥；密钥与密码安全存储在系统钥匙串；首次连接核验 `known_hosts` SHA256 指纹；支持主密码与 macOS Touch ID 应用锁。
- **多标签终端**：多标签页与左右／上下分屏、本机 Local Shell、`⌘F` 历史搜索、多会话广播输入（Broadcast input）、带 `{{变量}}` 占位符的命令片段（Snippets）、asciicast v2（`.cast`）录屏与日志记录、断线自动退避重连。
- **SFTP 文件管理**：内置本地／远端双栏 SFTP 浏览器，支持拖拽与粘贴上传、传输进度、冲突确认以及内置 UTF-8 文本编辑器（单文件上限 2 MiB）。
- **端口转发、代理与跳板链**：支持 Local（`-L`）、Remote（`-R`）和 Dynamic SOCKS5（`-D`）端口转发；支持保存并复用带鉴权的 SOCKS5 / HTTP CONNECT 网络代理（支持首跳与跳板内网 Mid-chain）；支持多步跳板链（ProxyJump）编排与穿透链路的端到端可达性测速。
- **加密备份与同步**：支持 Argon2id + secretbox 加密的 `.pierbackup` 导出与恢复，以及基于共享文件夹（如 iCloud Drive）的跨设备手动加密同步。

## 安装（macOS）

1. 前往 [GitHub Releases](https://github.com/onwl007/pier/releases) 下载对应架构的安装包：
   - Apple Silicon（M1 / M2 / M3 / M4）：`pier-<version>-arm64.dmg`
   - Intel Mac：`pier-<version>-amd64.dmg`
2. 双击 `.dmg`，将 `Pier.app` 拖入「应用程序」文件夹。
3. 如首次打开遇到 macOS 提示“无法验证开发者”，在终端执行一次解除隔离标记即可：
   ```sh
   xattr -cr /Applications/Pier.app
   ```

## 基本使用

- **主机操作**：单击主机查看详情，双击直接连接，右键可编辑、复制、测试连通性或删除；在同组内拖拽可调整排序。
- **快速连接（`⌘T`）**：支持输入已保存的主机名，或直接输入 `user@host:port`（IPv6 使用 `user@[地址]:port`）发起临时会话。
- **命令面板（`⌘K`）**：快速搜索命令、切换标签、跳转分组或连接主机。

### 常用快捷键

| 快捷键 | 功能 |
| --- | --- |
| `⌘N` | 新建主机 |
| `⌘T` | 快速连接 |
| `⌘K` | 打开命令面板 |
| `⌘W` | 关闭当前标签 |
| `⌘1` – `⌘9` | 切换到指定标签 |
| `⌘⇧[` / `⌘⇧]` | 切换到上一个／下一个标签 |
| `⌘\` | 显示／隐藏侧边栏 |
| `⌘F` | 在终端输出中搜索 |
| `⌘,` | 打开设置 |
| `⌘⇧L` | 立即锁定应用（启用应用锁后） |

## 本地开发与构建

### 环境要求

- Go 1.27+（见 [go.mod](go.mod)）
- macOS 13.0+（构建 `.app` / `.dmg` 安装包需要在 macOS 环境执行）

### 常用命令

```sh
# 启动开发模式（热重载）
go tool mygo dev

# 运行静态检查与单元测试（含内置 SSH 服务器集成测试）
go tool mygo vet .
CGO_ENABLED=0 go test ./...

# 本地构建 macOS .app 与 .dmg（产物输出到 build/）
go tool mygo build -platform darwin/arm64

# 同时构建 Apple Silicon 与 Intel 双架构安装包
go tool mygo build -platform darwin/arm64,darwin/amd64

# 启动本地回环测试 SSH 服务器（也可用于测试跳板机）
go run ./tools/devsshd -addr 127.0.0.1:2222 -password test
```

### 端到端测试（macOS）

```sh
# 真实 SSH 终端测试（验证 top、Vim 与窗口尺寸同步）
go test -tags e2e ./tools/devsshd

# macOS 登录钥匙串与 RSA-4096 备份恢复测试
go test -tags e2e -run TestMacKeychainLargePrivateKey ./internal/store
```
