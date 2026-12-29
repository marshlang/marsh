package main

import (
	"fmt"
	"os"

	"github.com/marshlang/marsh/internal/lsp"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Println("marshd 0.1.0-dev")
		return
	}
	srv := lsp.NewServer(os.Stdout)
	if err := srv.Serve(os.Stdin); err != nil {
		fmt.Fprintf(os.Stderr, "marshd: %v\n", err)
		os.Exit(1)
	}
}
