package main

import (
	"os"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/officeconvert"
)

var version = "dev"

func main() {
	os.Exit(gearkit.Main(gearkit.Gear{
		Name: "officeconvert", Version: version, Manifest: officeconvert.Manifest, Open: officeconvert.Open,
	}, os.Args[1:], os.Stdout, os.Stderr))
}
