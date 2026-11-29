package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/danushkastanley/kube-memlens/internal/cli"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

func main() {
	err := cli.Execute(os.Stdout, os.Stderr)
	if errors.Is(err, cli.ErrInterrupted) {
		// 128 plus SIGINT, as a shell reports a command ended by Ctrl+C.
		os.Exit(130)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitCode(err))
	}
}

// exitCode is 1 unless the command chose another status. Commands on the
// ADR 0034 contract choose one; every other command keeps exiting 1 until 2.0.0.
func exitCode(err error) int {
	var exitErr *output.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.Code
	}
	return 1
}
