package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/installgen"
)

func main() {
	root := flag.String("root", "", "path to cmd/origin-world/packs (required)")
	output := flag.String("out", "", "write a new absolute .go file outside the checkout")
	verify := flag.String("verify", "", "verify an absolute .go candidate outside the checkout")
	flag.Parse()
	useOutput, useVerify := false, false
	flag.Visit(func(option *flag.Flag) {
		useOutput = useOutput || option.Name == "out"
		useVerify = useVerify || option.Name == "verify"
	})
	if *root == "" || flag.NArg() != 0 || useOutput && useVerify || useVerify && *verify == "" {
		flag.Usage()
		os.Exit(2)
	}

	var err error
	switch {
	case useVerify:
		err = installgen.VerifyCandidate(*root, *verify)
		if err == nil {
			fmt.Println("Registry candidate verified; installed.go unchanged.")
		}
	case *output == "":
		var dirs []string
		dirs, err = installgen.Check(*root)
		if err == nil {
			fmt.Printf("Registry is current (%d packs).\n", len(dirs))
		}
	default:
		err = installgen.WriteCandidate(*root, *output)
		if err == nil {
			fmt.Printf("Wrote registry candidate to %s\n", *output)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
