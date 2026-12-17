package main

import (
	"fmt"
	"io"
	"os"

	"agent-security/internal/demo"
)

const usage = "Usage: agent-security demo\n"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		_, err := io.WriteString(out, usage)
		return err
	}
	if len(args) != 1 {
		return fmt.Errorf("unexpected arguments %q", args)
	}

	switch args[0] {
	case "demo":
		return demo.Run(out)
	case "help", "-h", "--help":
		_, err := io.WriteString(out, usage)
		return err
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
