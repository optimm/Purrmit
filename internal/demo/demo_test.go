package demo

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

func TestRunMatchesTranscript(t *testing.T) {
	want, err := os.ReadFile("testdata/demo.golden")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(&out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("Run transcript differs from testdata/demo.golden\nGot:\n%s\nWant:\n%s", out.Bytes(), want)
	}
}

func TestRunReportsWriteFailure(t *testing.T) {
	err := Run(closedWriter{})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Run error = %v, want %v", err, io.ErrClosedPipe)
	}
}

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
