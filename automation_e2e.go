//go:build e2e

package main

// Test builds (go build -tags e2e) can be driven from outside through
// MYGO_AUTOMATION's socket, with mygo-automation. Never in releases.
// They keep secrets in memory, so that rebuilding them never asks for the
// Keychain.
import (
	_ "github.com/egoist/mygo/plugins/automation"

	"mygoterm/internal/store"
)

func init() { store.DefaultSecrets = &store.MemorySecrets{} }
