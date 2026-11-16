# MyGoTerm

个人自用的 SSH 客户端（对标 Termius），用 [MyGo](https://mygo.run/docs) 原生 UI 编写，纯 Go、无 WebView、无 cgo。

需求与路线图见 [docs/PRD.md](docs/PRD.md)。

## 当前（M0 MVP）

- 主机增删改查、搜索（SQLite，`~/Library/Application Support/MyGoTerm/hosts.db`）
- 密码 / 私钥（含口令）/ SSH Agent 认证；密码与口令存 macOS 钥匙串
- 多标签 SSH 终端（Ghostty 终端内核），窗口大小同步、断线提示与重连、keep-alive
- known_hosts 首次信任并写入 `~/.ssh/known_hosts`，指纹变化拒绝连接

## M1 进行中

- 跳板机链（ProxyJump）：主机表单选"Jump host"，可多跳（A → B → 目标），每跳用各自的认证，自动防环
- 首次连接在标签页内显示主机指纹（SHA256）请你确认，确认后才写入 known_hosts；跳板机每一跳分别确认。指纹变化时醒目告警并拒绝连接
- 从 `~/.ssh/config` 导入：侧栏 ⬇ 按钮。支持 Host / HostName / User / Port / IdentityFile / ProxyJump / Include，已存在的主机和用 ProxyCommand 的主机默认不勾选

快捷键：⌘N 新建主机，⌘W 关闭标签，⌘1…9 切换标签，⌘⇧[ / ⌘⇧] 前后切换。
侧栏主机：单击选中，双击连接，右键编辑 / 删除。

## 开发

```sh
go tool mygo dev     # 开发模式（热重载）
go test ./...        # 测试（含内置 SSH 服务器的集成测试）
go tool mygo build   # 打包 .app + .dmg 到 build/

# 本地测试用 SSH 服务器（只监听回环地址，也可当跳板机）
go run ./tools/devsshd -addr 127.0.0.1:2222 -password test
```
