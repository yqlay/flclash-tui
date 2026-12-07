//go:build linux && !cgo && cli

package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeDirectoryKeepsExistingFallbackAfterLogin(t *testing.T) {
	root := t.TempDir()
	runUser := filepath.Join(root, "run-user")
	preferred := filepath.Join(runUser, "flclash")
	fallback := filepath.Join(root, "fallback")

	check := func(want string) {
		t.Helper()
		if got := selectRuntimeDirectory(runUser, fallback); got != want {
			t.Fatalf("runtime directory = %q, want %q", got, want)
		}
	}
	check(fallback)
	if err := os.Mkdir(runUser, 0o700); err != nil {
		t.Fatal(err)
	}
	check(preferred)
	if err := os.Symlink(runUser, fallback); err != nil {
		t.Fatal(err)
	}
	check(preferred)
	if err := os.Remove(fallback); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(fallback, 0o700); err != nil {
		t.Fatal(err)
	}
	check(fallback)
	if err := os.Mkdir(preferred, 0o700); err != nil {
		t.Fatal(err)
	}
	check(preferred)
}
