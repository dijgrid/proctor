package main

import (
	"os"

	"github.com/dijgrid/proctor/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
