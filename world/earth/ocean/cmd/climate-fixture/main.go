// Command climate-fixture writes a synthetic base pack and checks it with ocean.Load.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/ocean/internal/climatefixture"
)

func main() {
	resolution := flag.String("resolution", "5", "world grid resolution in degrees: 5 or 0.5")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: climate-fixture [-resolution 5|0.5] NEW_DIRECTORY")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || (*resolution != "5" && *resolution != "0.5") {
		flag.Usage()
		os.Exit(2)
	}

	dir := flag.Arg(0)
	if err := climatefixture.Write(dir, *resolution == "0.5"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	pack, err := ocean.Load(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Synthetic fixture only: %dx%d world grid, %d payloads, manifest SHA-256 %s\n",
		pack.Grid.Rows, pack.Grid.Cols, len(pack.Files), pack.ManifestSHA256)
}
