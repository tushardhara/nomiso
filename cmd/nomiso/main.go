// Command nomiso is the Nōmiso CLI.
//
// Only "version" works so far. The commands described in docs/PRD.md are
// added from milestone M1.
package main

import (
	"fmt"
	"os"

	"github.com/tushardhara/nomiso/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version", "--version", "-v":
		fmt.Println("nomiso", version.Version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "nomiso: %q is not implemented yet, see docs/PRD.md\n", os.Args[1])
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: nomiso <command>\n\ncommands:\n  version   print the version")
}
