// tailrestore puts back both original files archived by timeline recovery.
package main

import (
	"fmt"
	"os"

	"github.com/origin-realm/origin/worldpack/timeline"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: tailrestore <timeline-directory> <recovery-tail-file.json>")
		os.Exit(2)
	}
	if err := timeline.RestoreInterrupted(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
