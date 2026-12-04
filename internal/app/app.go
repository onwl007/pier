// Package app is Pier's state and its native UI.
package app

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"

	"pier/internal/platform"
	"pier/internal/sshx"
	"pier/internal/store"
)

type tabState int

const (
	tabConnecting tabState = iota
	tabConnected
	tabClosed // the session ended; the terminal still shows what it printed
	tabFailed // connecting failed; err says why
)

// tab is one session: a terminal connected to a host.
type tab struct {
	split           *terminalSplit
	pane            ui.Handle
	tabBtn          ui.Handle
	log             *sessionLog
	files           *fileBrowser
	rules           []store.ForwardRule
	pendingForwards []string
	forwards        map[string]*activeForward
	local           bool
	finding         bool
	findText        string
	findField       ui.Handle
	terminalField   ui.Handle
	id              int
	host            store.Host
	title           string // the remote shell's title, once it sets one
	hopStatus       string
	hopEndpoint     string
	state           tabState
	err             string
	// keyChanged is set when connecting failed as the server's host key
	// is not the one known: err then explains.
	keyChanged bool
	// ask is the new host key the connection waits to have trusted.
	challenge  *authChallenge
	ask        *hostKeyAsk
	term       *terminal.Terminal
	sess       *sshx.Session
	attempts   int
	retryTimer *time.Timer
	cancel     context.CancelFunc // stops connecting
}

// hostKeyAsk is a question to the user: trust this host key?
type hostKeyAsk struct {
	key    sshx.HostKey
	answer chan<- bool // buffered: answering never blocks
}

func (t *tab) label(localLabel string) string {
	if t.title != "" {
		return t.title
	}
	if t.local {
		return localLabel
	}
	return t.host.Title()
}

// app is the window's state. It is read and changed on the main thread
// only: by the view, and by goroutines through post.
type app struct {
	broadcast broadcastInput
	syncing   *folderSyncDialog
	lock      applicationLock
	logging   *logDialog
	backup    *backupDialog
	win       *mygo.Window
	store     *store.Store

	groups           store.Groups
	groupPaths       map[string]string
	credentials      []store.Credential
	proxies          []store.Proxy
	savedSnippets    []store.Snippet
	savedForwards    []store.ForwardRule
	hostForwards     map[string][]store.ForwardRule
	library          *credentialDialog
	proxyLibrary     *proxyDialog
	grouping         groupDialog
	hosts            []store.Host
	selected         string // the ID of the host chosen in Vault
	inspectGroup     string // non-empty when inspecting a group folder card
	vaultSection     string // "", "recent", "keychain", "snippets", "forwards", or group ID
	vaultListMode    bool   // false = default Grid cards, true = compact List
	sidebarHidden    bool   // auto-collapsed in terminal/SFTP, toggleable with Cmd+\ / Ctrl+\
	expandedGroups   map[string]bool
	collapsedBuckets map[string]bool
	query            string
	loadErr          string

	tabs              []*tab
	active            int // index into tabs, -1 for the home page
	nextID            int
	tabBarHandle      ui.Handle
	homeTabHandle     ui.Handle
	tabAnimDir        int     // -1 moving left, +1 moving right, 0 stationary
	tabAnimKeyboard   bool    // true when last tab switch was triggered by keyboard shortcut
	lastTabBarW        float32 // tracks window width to exempt resize from capsule motion
	lastTabBarCompact  bool
	sidebarListHandle  ui.Handle
	sidebarNavHandles  map[string]*ui.Handle
	sidebarAnimDir     int     // -1 moving up, +1 moving down, 0 stationary
	sidebarKeyboard    bool    // true when sidebar toggled via keyboard shortcut
	lastSidebarW       float32 // tracks sidebar width to exempt resize from capsule motion
	lastSidebarCompact bool
	viewModeHandle     ui.Handle
	viewGridHandle     ui.Handle
	viewListHandle     ui.Handle
	viewModeAnimDir    int
	lastVaultW         float32 // tracks viewport width to exempt resize from host reflow motion
	lastVaultCols      int

	forwardRuns   map[string]*activeForward
	forwarding    forwardDialog
	forwardFilter string
	preferences   store.TerminalSettings
	terminalTheme *terminal.Theme
	settings      settingsDialog
	snippets      snippetDialog
	launcher      launcher
	form          hostForm
	deleting      deleteDialog
	duplicating   duplicateDialog
	importing     importDialog
	toast         string

	// postFn, if set, replaces post, as in tests, which have no window.
	postFn func(func())

	// sftpRunFn, if set, overrides SSH session SFTP execution for in-memory tests.
	sftpRunFn func(context.Context, func(*sftp.Client) error) error

	// locale tracks the active UI locale from the latest frame; getLocaleFn
	// and setLocaleFn allow tests to override mygo.App's locale hooks.
	locale      string
	getLocaleFn func() string
	setLocaleFn func(string)

	// Responsive / mobile-friendly state & terminal extra-keys accessory bar.
	mobileDrawer      bool
	mobileInspector   bool
	extraKeysOverride *bool
	extraCtrl         bool
	extraAlt          bool
	extraKeysSendFn   func(tb *tab, data []byte)

	// Host TCP latency diagnostics.
	probes  map[string]*probeState
	probeFn func(ctx context.Context, address string, port int, proxyURL string) (time.Duration, error)

	// plat provides OS capabilities and native integrations (defaults to platform.Current()).
	plat platform.Platform
}

func newApp(plat platform.Platform) *app {
	if plat == nil {
		plat = platform.Current()
	}
	return &app{active: -1, preferences: store.DefaultTerminalSettings(), plat: plat}
}

func (a *app) platform() platform.Platform {
	if a.plat != nil {
		return a.plat
	}
	return platform.Current()
}

func (a *app) caps() platform.Capabilities {
	return a.platform().Caps()
}

func (a *app) modKey() string {
	return a.caps().ModKey
}

// post runs fn on the main thread and redraws the window.
func (a *app) post(fn func()) {
	if a.postFn != nil {
		a.postFn(fn)
		return
	}
	if a.win != nil {
		a.win.Update(fn)
	}
}

// reload reads the hosts again.
func (a *app) reload() {
	if a.store == nil {
		return
	}
	hosts, err := a.store.Hosts(context.Background())
	if err != nil {
		a.loadErr = err.Error()
		return
	}
	groups, err := a.store.Groups(context.Background())
	if err != nil {
		a.loadErr = err.Error()
		return
	}
	items, err := a.store.Credentials(context.Background())
	if err != nil {
		a.loadErr = err.Error()
		return
	}
	proxies, err := a.store.Proxies(context.Background())
	if err != nil {
		a.loadErr = err.Error()
		return
	}
	snippets, err := a.store.Snippets(context.Background())
	if err == nil {
		a.savedSnippets = snippets
	}
	forwards, err := a.store.AllForwardRules(context.Background())
	if err == nil {
		a.savedForwards = forwards
		byHost := make(map[string][]store.ForwardRule)
		for _, r := range forwards {
			byHost[r.HostID] = append(byHost[r.HostID], r)
		}
		a.hostForwards = byHost
	}
	a.credentials = items
	a.proxies = proxies
	a.groups = groups
	a.groupPaths = make(map[string]string, len(groups))
	for id := range groups {
		a.groupPaths[id] = groups.Path(id)
	}
	if a.vaultSection != "" && a.vaultSection != "recent" && a.vaultSection != "keychain" && a.vaultSection != "snippets" && a.vaultSection != "forwards" && a.vaultSection != "proxies" {
		if _, ok := groups[a.vaultSection]; !ok {
			a.vaultSection = ""
		}
	}
	if a.inspectGroup != "" {
		if _, ok := groups[a.inspectGroup]; !ok {
			a.inspectGroup = ""
		}
	}
	a.hosts, a.loadErr = hosts, ""
}

func (a *app) hostByID(id string) (store.Host, bool) {
	for _, h := range a.hosts {
		if h.ID == id {
			return h, true
		}
	}
	return store.Host{}, false
}
