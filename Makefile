ARCH := $(shell uname -m | sed 's/x86_64/amd64/')
APP_NAME := Pier.app
BUILD_APP := build/darwin-$(ARCH)/$(APP_NAME)
INSTALL_APP := /Applications/$(APP_NAME)

.PHONY: dev test build install

# 启动热重载开发模式
dev:
	go tool mygo dev

# 运行静态检查与单元测试
test:
	go tool mygo vet .
	CGO_ENABLED=0 go test ./...

# 构建当前架构的 macOS .app 与 .dmg
build:
	go tool mygo build -platform darwin/$(ARCH)

# 快速构建本地 .app 并覆盖安装到 /Applications，随后重新打开
install:
	go tool mygo build -platform darwin/$(ARCH) -skip-dmg
	@osascript -e 'tell application "Pier" to quit' 2>/dev/null || true
	@sleep 0.5
	rm -rf "$(INSTALL_APP)"
	cp -R "$(BUILD_APP)" "$(INSTALL_APP)"
	open "$(INSTALL_APP)"
