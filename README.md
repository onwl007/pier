# MyGoTerm

个人自用的 SSH 客户端（对标 Termius），用 [MyGo](https://mygo.run/docs) 原生 UI 编写，纯 Go、无 WebView、无 cgo。

需求与路线图见 [docs/PRD.md](docs/PRD.md)。

## 当前（M0 MVP）

- 主机增删改查、搜索（SQLite，`~/Library/Application Support/MyGoTerm/hosts.db`）
- 密码 / 私钥（含口令）/ SSH Agent 认证；密码与口令存 macOS 钥匙串
- 多标签 SSH 终端（Ghostty 终端内核），窗口大小同步、断线提示与重连、keep-alive
- known_hosts 首次信任并写入 `~/.ssh/known_hosts`，指纹变化拒绝连接

快捷键：⌘N 新建主机，⌘W 关闭标签，⌘1…9 切换标签，⌘⇧[ / ⌘⇧] 前后切换。
侧栏主机：单击选中，双击连接，右键编辑 / 删除。

## 开发

```sh
go tool mygo dev     # 开发模式（热重载）
go test ./...        # 测试（含内置 SSH 服务器的集成测试）
go tool mygo build   # 打包 .app + .dmg 到 build/
```
