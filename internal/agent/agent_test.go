package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPCI(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "0000:01:00.0")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"vendor": "0x1234\n", "device": "0xabcd\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ds, err := PCI(root, "node", "guest")
	if err != nil || len(ds) != 1 || ds[0].Model != "0x1234:0xabcd" || ds[0].ID != "node/0000:01:00.0" || ds[0].Provider != "pci" {
		t.Fatal(ds, err)
	}
}
