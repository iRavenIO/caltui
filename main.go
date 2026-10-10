package main

import (
	"fmt"
	"os"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("caltui", version)
		return
	}
	fmt.Println("caltui: work in progress")
}
