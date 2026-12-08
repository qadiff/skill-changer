package main

import (
	"os"

	"github.com/qadiff/skill-changer/internal/cli"
)

var buildVersion = "dev"

func main() {
	os.Exit(cli.Main(buildVersion))
}
