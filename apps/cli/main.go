package main

import (
	"os"

	"github.com/butttons/mote/apps/cli/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
