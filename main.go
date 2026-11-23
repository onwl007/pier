// Pier is an SSH client in MyGo's native UI.
package main

import (
	"log"

	"pier/internal/app"
	"pier/internal/platform"
)

func main() {
	platform.RegisterPlugins()
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
