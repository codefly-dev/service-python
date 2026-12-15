// Package uvproject is what a uv-managed Python service's image recipe and
// runtime read from its project, shared by every Python agent that builds a
// uv project into an image (python-fastapi, python-connect):
//
//   - the build context a `[tool.uv.sources]` path leaving the project needs
//     (sources.go), assembled so every relative path resolves in the builder
//     stage as it does on the host, with nothing in pyproject.toml or uv.lock
//     rewritten;
//   - the uv workspace a project is a member of (workspace.go), which decides
//     where the lock is and what the recipe copies;
//   - the git commits uv.lock pins (gitsources.go), declared for the caller to
//     mirror into an image build and staged for a container's `uv sync`;
//   - the source trees the runtime stage copies (components.go).
//
// It reads; it never rewrites a project file.
package uvproject
