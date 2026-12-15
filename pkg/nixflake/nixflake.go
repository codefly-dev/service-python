// Package nixflake provisions the nix devShell a Python agent's nix runtime
// materializes.
//
// In nix mode an agent runs the service through a NixEnvironment rooted at the
// service's source dir, which materializes the devShell from a flake.nix
// there. User projects don't ship one, so this embeds a codefly flake
// (python3 + uv) and writes it into the source dir when absent — a
// user-supplied flake.nix is respected (never overwritten).
package nixflake

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed nix/flake.nix
var flakeNix string

//go:embed nix/flake.lock
var flakeLock string

// Ensure writes the embedded flake (python3 + uv) into dir unless a flake.nix
// already exists there.
func Ensure(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "flake.nix")); err == nil {
		return nil // user (or a prior run) already provides one
	}
	if err := os.WriteFile(filepath.Join(dir, "flake.nix"), []byte(flakeNix), 0o644); err != nil {
		return fmt.Errorf("write flake.nix: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "flake.lock"), []byte(flakeLock), 0o644); err != nil {
		return fmt.Errorf("write flake.lock: %w", err)
	}
	return nil
}
