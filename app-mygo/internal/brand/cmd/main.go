// Command cmd writes resources/icon.png (1024 px) for packaging.
package main

import (
	"log"
	"os"

	"github.com/vpsmaster/app-mygo/internal/brand"
)

func main() {
	if err := os.WriteFile("resources/icon.png", brand.Icon(1024, true), 0o644); err != nil {
		log.Fatal(err)
	}
}
