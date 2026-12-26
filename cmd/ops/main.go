// Command ops runs the goetics/ops MCP server (`ops serve`) and validates
// configuration files (`ops validate`).
package main

import (
	"context"
	"io"
	"os"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	panic("not implemented")
}
