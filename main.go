// MyGoTerm is an SSH client in MyGo's native UI.
package main

import (
	"log"

	"mygoterm/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
