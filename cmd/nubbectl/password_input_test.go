package main

import (
	"strings"
	"testing"
)

func TestReadUserPasswordRejectsOversizedStdin(t *testing.T) {
	for _, n := range []int{4096, 4097, 8192} {
		input := strings.Repeat("a", n)
		got, err := readUserPassword(&apiOptions{stdin: strings.NewReader(input)}, true)
		if n == 4096 {
			if got != input || err != nil {
				t.Fatalf("maximum length input: got %d bytes, %v", len(got), err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("oversized input %d: got %d bytes, %v", n, len(got), err)
		}
	}
}
