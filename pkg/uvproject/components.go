package uvproject

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// TestsPackage is the test tree a Python agent scaffolds beside src. It is
// importable locally but is not part of the application, so an image does not
// ship it.
const TestsPackage = "tests"

// IsEphemeralSourceDirectory reports whether name is a Python build output or
// tool cache: never an input to an image build, and never a package of the
// application.
func IsEphemeralSourceDirectory(name string) bool {
	return ephemeralSourceDirectories[name]
}

// ImageComponents is every service-relative source tree the runtime stage
// copies: the components the agent always ships (code/src, which the ASGI
// server imports the app from) and every other top-level Python package in the
// project directory.
//
// Locally the service runs from code/, so every package beside src is
// importable twice over — from the working directory the server puts on
// sys.path, and from the project uv installs. The image installs dependencies
// only (`uv sync --no-install-project`) and runs from /app/code, so a sibling
// package it does not copy is a service that passes every local run and dies
// in the container with ModuleNotFoundError. Copying each package keeps the
// working directory the one thing that makes them importable in both places.
//
// A package is a directory holding __init__.py. Build outputs and tool caches
// are never packages of the application, and neither is the test tree.
func ImageComponents(sourceDir string, shipped []string) ([]string, error) {
	components := append([]string(nil), shipped...)
	carried := map[string]bool{}
	for _, component := range components {
		carried[component] = true
	}
	entries, err := os.ReadDir(sourceDir)
	if err != nil {
		return nil, fmt.Errorf("cannot list the Python project at %s: %w", sourceDir, err)
	}
	var packages []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == TestsPackage || ephemeralSourceDirectories[name] || strings.HasPrefix(name, ".") {
			continue
		}
		component := path.Join(filepath.Base(sourceDir), name)
		if carried[component] {
			continue
		}
		marker, err := os.Stat(filepath.Join(sourceDir, name, "__init__.py"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !marker.Mode().IsRegular() {
			continue
		}
		packages = append(packages, component)
	}
	sort.Strings(packages)
	return append(components, packages...), nil
}

// DockerignoreOf names the ignore file only when this build rendered one.
// Probing the destination instead would adopt a stale file: the executor copies
// the referenced ignore to the path buildx discovers, so one left behind by an
// older template set would silently keep files out of the image.
func DockerignoreOf(emitted []string) string {
	for _, name := range emitted {
		if name == "dockerignore" {
			return name
		}
	}
	return ""
}
