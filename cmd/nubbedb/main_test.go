package main

import (
	"os"
	"strings"
	"testing"
)

func TestReadPasswordRejectsEmptyTerminalInput(t *testing.T) {
	_, err := readPasswordInput(os.Stdin, func(int) bool { return true }, func(int) ([]byte, error) { return nil, nil })
	if err == nil || !strings.Contains(err.Error(), "zero length") {
		t.Fatalf("readPasswordInput error = %v", err)
	}
}
