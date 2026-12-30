//go:build !windows

package inventory

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"
)

// TestExecutableProbeCodexIgnoresSpecialPackageManifests verifies that a
// package manifest path occupied by a special file (a FIFO blocks readers)
// fails closed without the probe hanging or executing anything.
func TestExecutableProbeCodexIgnoresSpecialPackageManifests(t *testing.T) {
	platform, triple, hostOK := codexNpmPlatform()
	if !hostOK {
		platform, triple = "linux-x64", "x86_64-unknown-linux-musl"
	}
	layout := newCodexLayout(t, platform, triple)
	if err := os.Remove(layout.rootPkg); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(layout.rootPkg, 0o600); err != nil {
		t.Fatal(err)
	}
	type probeOutcome struct{ result ProbeResult }
	done := make(chan probeOutcome, 1)
	go func() {
		result, err := NewExecutableProbe()(context.Background(), ProbeRequest{Component: ComponentCodex, Path: layout.link})
		if err != nil {
			t.Errorf("probe with FIFO manifest: %v", err)
		}
		done <- probeOutcome{result}
	}()
	select {
	case outcome := <-done:
		if outcome.result.Compatible {
			t.Fatalf("FIFO package manifest reported compatible: %#v", outcome.result)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("probe blocked reading a special-file package manifest")
	}
	assertNoTrap(t, layout)
}
