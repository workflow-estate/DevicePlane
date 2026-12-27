package main

import (
	"strings"
	"testing"
)

func TestFirmwareWriteOptIn(t *testing.T) {
	for _, op := range []string{"install", "activate", "stage"} {
		err := firmwareCommand([]string{"-device", "test", "-plan", "missing", "-trust-key", "missing", "-operation", op})
		if err == nil || !strings.Contains(err.Error(), "-apply") {
			t.Fatal(op, err)
		}
	}
}
