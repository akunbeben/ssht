package main

import (
	"fmt"
	"os"

	"github.com/akunbeben/ssht/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		if text := err.Error(); text != "" {
			fmt.Fprintf(os.Stderr, "Error: %s\n", text)
		}
		os.Exit(cmd.ExitCode(err))
	}
}
