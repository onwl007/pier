// MyGoTerm is an SSH client in MyGo's native UI.
package main

import (
	"log"

	"github.com/egoist/mygo"
	nativeupdater "github.com/egoist/mygo/plugins/updater/native"

	"mygoterm/internal/app"
)

func main() {
	mygo.Use(nativeupdater.Plugin)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
