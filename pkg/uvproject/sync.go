package uvproject

import (
	"context"
	"errors"
	"path"
	"path/filepath"

	builderv1 "github.com/codefly-dev/core/generated/go/codefly/services/builder/v1"
	runners "github.com/codefly-dev/core/runners/base"
	"github.com/codefly-dev/core/runners/gitsource"
)

// RuntimeGitMount is where a container runner mounts the directory the locked
// git sources are staged in (SyncOptions.StageDir), read-only.
const RuntimeGitMount = "/run/codefly/uvsources"

// SyncOptions says where `uv sync` runs and how.
type SyncOptions struct {
	// ServiceDir is the service root, SourceDir the Python project in it,
	// where `uv sync` runs.
	ServiceDir, SourceDir string
	// Container is whether env is a container. Only a container stages the
	// locked git sources: a native or Nix run resolves with the host's own git.
	Container bool
	// StageDir is the host directory a container mounts at RuntimeGitMount,
	// which the locked git sources are mirrored into for the duration of the
	// sync. Required when Container is set.
	StageDir string
}

// Sync runs `uv sync` for the project in env.
//
// Dependency resolution stays native for native and Nix runners. For a
// container it stages the service's exact locked git revisions with the host's
// git — which holds the credentials the container does not — and removes those
// mirrors as soon as uv finishes reading them; uv reads the original lock with
// `--locked`.
func Sync(ctx context.Context, env runners.RunnerEnvironment, options SyncOptions) (err error) {
	var staged *gitsource.Prefetch
	defer func() { err = errors.Join(err, staged.Close()) }()
	command := []string{"uv", "sync"}
	if options.Container {
		root, err := WorkspaceRoot(options.ServiceDir, options.SourceDir)
		if err != nil {
			return err
		}
		if root == "" {
			root = options.SourceDir
		}
		downloads, _, err := LockedGitSources(filepath.Join(root, "uv.lock"))
		if err != nil {
			return err
		}
		if len(downloads) > 0 {
			if options.StageDir == "" {
				return errors.New("a container sync of locked git sources needs a stage directory")
			}
			staged = gitsource.New(options.StageDir)
			mirrors, err := staged.MirrorsFor(ctx, &builderv1.DockerBuildRecipe{Name: "uv sync", GitSourceDownloads: downloads})
			if err != nil {
				return err
			}
			dir := path.Join(RuntimeGitMount, filepath.Base(mirrors[SourcesContext]))
			command = []string{"sh", "-ec", gitMirrorSync, "uv-sync"}
			for _, mirror := range GitMirrors(downloads) {
				command = append(command, "file://"+path.Join(dir, mirror.Path), mirror.Repository)
			}
		}
	}
	proc, err := env.NewProcess(command[0], command[1:]...)
	if err != nil {
		return err
	}
	proc.WithDir(options.SourceDir)
	return proc.Run(ctx)
}

// gitMirrorSync appends to the container's own Git configuration for this
// dependency-sync process. Repository URLs are positional arguments, never
// shell source.
const gitMirrorSync = `
n=${GIT_CONFIG_COUNT:-0}
case "$n" in ""|*[!0-9]*) echo "invalid inherited GIT_CONFIG_COUNT" >&2; exit 1;; esac
while [ "${n#0}" != "$n" ] && [ -n "${n#0}" ]; do n=${n#0}; done
[ "${#n}" -le 4 ] || { echo "GIT_CONFIG_COUNT too large" >&2; exit 1; }
while [ "$#" -gt 0 ]; do
    export "GIT_CONFIG_KEY_$n=url.$1.insteadOf" "GIT_CONFIG_VALUE_$n=$2"
    n=$((n+1))
    shift 2
done
export GIT_CONFIG_COUNT=$n GIT_TERMINAL_PROMPT=0
exec uv sync --locked
`
