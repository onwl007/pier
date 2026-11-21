package app

import (
	"errors"
	"strings"
	"testing"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
	"mygoterm/locales"
)

func TestI18nChineseUIViews(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()

	tt.SetLocale("zh-Hans")

	prod, err := a.store.SaveGroup(ctx, store.Group{Name: "生产环境", Username: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := a.store.SaveGroup(ctx, store.Group{Name: "东京节点", Parent: prod.ID})
	if err != nil {
		t.Fatal(err)
	}
	api, err := a.store.Save(ctx, store.Host{
		Label:   "api-01",
		Address: "10.0.1.5",
		GroupID: sub.ID,
		Auth:    store.AuthGroup,
		Color:   "Purple",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	a.selected = api.ID
	tt.Frame()

	for _, want := range []string{"全部主机", "主机", "钥匙串", "命令片段", "端口转发", "分组", "本地终端", "连接地址", "认证方式"} {
		if !tt.HasText(want) {
			t.Fatalf("Chinese Vault missing %q in %q", want, tt.Texts())
		}
	}

	// Group drill-down shows Chinese group defaults bar and subgroups header.
	a.selectVaultSection(prod.ID)
	tt.Frame()
	for _, want := range []string{"组默认：", "子分组", "编辑默认配置…"} {
		if !tt.HasText(want) {
			t.Fatalf("Chinese Group view missing %q in %q", want, tt.Texts())
		}
	}

	// Command palette shows Chinese labels and supports English alias search.
	a.commandPalette()
	tt.Frame()
	if !tt.HasText("快速连接") || !tt.HasText("新建主机") {
		t.Fatalf("Chinese Command Palette missing expected actions: %q", tt.Texts())
	}
	a.launcher.query = "settings"
	tt.Frame()
	if !tt.HasText("设置") {
		t.Fatalf("English alias search in Chinese Command Palette did not match 设置: %q", tt.Texts())
	}
	a.launcher.open = false

	// Host form shows Chinese section headers and options.
	a.editHost(api)
	tt.Frame()
	for _, want := range []string{"编辑主机", "基本连接", "身份认证", "跳板与代理", "紫色"} {
		if !tt.HasText(want) {
			t.Fatalf("Chinese Host Form missing %q in %q", want, tt.Texts())
		}
	}
	a.form.open = false

	// App lock screen renders in Chinese.
	a.lock.verifier = make([]byte, verifierSize)
	a.lock.locked = true
	tt.Frame()
	if !tt.HasText("MyGoTerm 已锁定") || !tt.HasText("解锁") {
		t.Fatalf("Chinese Lock screen missing expected text: %q", tt.Texts())
	}
}

func TestI18nLanguageSwitchAndCanonicalPersistence(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()

	chosen := "en"
	a.getLocaleFn = func() string { return chosen }
	a.setLocaleFn = func(tag string) {
		chosen = tag
		tt.SetLocale(tag)
		a.locale = tag
	}

	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("All Hosts") {
		t.Fatalf("expected English Vault, got %q", tt.Texts())
	}

	// Open Settings and switch Language from English to 简体中文.
	a.openSettings()
	tt.Frame()
	if err := tt.Click("English"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("简体中文"); err != nil {
		t.Fatal(err)
	}
	if chosen != "zh-Hans" {
		t.Fatalf("expected locale tag zh-Hans, got %q", chosen)
	}
	tt.Frame()
	if !tt.HasText("设置") || !tt.HasText("界面语言") {
		t.Fatalf("Settings did not switch to Chinese live: %q", tt.Texts())
	}

	// Choose Chinese cursor "竖线" and save: SQLite must persist canonical "Bar" and "" for follow-system theme.
	if err := tt.Click("方块"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("竖线"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	savedPrefs, err := a.store.TerminalSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if savedPrefs.Cursor != "Bar" {
		t.Fatalf("expected canonical cursor Bar, got %q", savedPrefs.Cursor)
	}
	if savedPrefs.Theme != "" {
		t.Fatalf("expected canonical empty theme for Follow system, got %q", savedPrefs.Theme)
	}

	// Save a new host in Chinese mode with color "紫色": SQLite must persist canonical "Purple".
	a.newHost()
	a.form.label = "cn-host"
	a.form.address = "10.0.2.9"
	a.form.color = "紫色"
	if !a.saveHost() {
		t.Fatalf("saveHost failed: %s", a.form.err)
	}
	hosts, err := a.store.Hosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || hosts[0].Color != "Purple" {
		t.Fatalf("expected canonical color Purple in SQLite, got %+v", hosts)
	}

	// Canonical forward direction mapping from Chinese label.
	zh := locales.In("zh-Hans")
	if got := directionFromLabel(zh, zh.FwdDirRemote()); got != "Remote" {
		t.Fatalf("expected canonical Remote, got %q", got)
	}
	if got := directionFromLabel(zh, zh.FwdDirDynamic()); got != "Dynamic" {
		t.Fatalf("expected canonical Dynamic, got %q", got)
	}
}

func TestI18nPlaceholdersAndExplain(t *testing.T) {
	for _, tag := range []string{"en", "zh-Hans"} {
		m := locales.In(tag)
		if !strings.Contains(m.SnipCommandPlaceholder(), "{{name}}") {
			t.Fatalf("%s SnipCommandPlaceholder missing literal {{name}}: %q", tag, m.SnipCommandPlaceholder())
		}
	}

	zh := locales.In("zh-Hans")
	msg := explainFor(zh, &sshx.HostKeyChangedError{Host: "example.com", Fingerprint: "SHA256:abc", KnownHosts: "/kh", Line: 7})
	if !strings.Contains(msg, "第 7 行") || !strings.Contains(msg, "SHA256:abc") {
		t.Fatalf("unexpected Chinese HostKeyChanged explain: %q", msg)
	}
	if got := explainFor(zh, errors.New("dial tcp: i/o timeout")); !strings.Contains(got, "连接超时") {
		t.Fatalf("unexpected Chinese timeout explain: %q", got)
	}
}
