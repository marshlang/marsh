package bundle

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBundleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	runner := filepath.Join(dir, "runner")
	out := filepath.Join(dir, "app")
	runnerBytes := []byte("FAKE-RUNNER-BINARY-DATA")
	payload := []byte("MARSH-BYTECODE-PAYLOAD-12345")

	if err := os.WriteFile(runner, runnerBytes, 0o755); err != nil {
		t.Fatalf("write runner: %v", err)
	}
	if _, ok, err := ReadEmbedded(runner); ok || err != nil {
		t.Fatalf("expected no embedded bundle in plain runner, got ok=%v err=%v", ok, err)
	}

	if err := Write(runner, out, payload); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	got, ok, err := ReadEmbedded(out)
	if err != nil || !ok {
		t.Fatalf("ReadEmbedded failed: ok=%v err=%v", ok, err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("got %q, want %q", got, payload)
	}
}
