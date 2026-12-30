// Command gencommands writes the generated part of the skill from the registry.
// Usage: go run ./internal/skill/gencommands/cmd [repo-root]
package main

import (
	"fmt"
	"os"

	"github.com/muthuishere/aos/internal/skill/gencommands"
)

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	if err := gencommands.WriteHostTable(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
