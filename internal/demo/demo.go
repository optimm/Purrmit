package demo

import "io"

// Run writes the offline demo to out.
func Run(out io.Writer) error {
	_, err := io.WriteString(out, "Agent Security offline demo\n")
	return err
}
