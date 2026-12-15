// Package launch holds what every Python agent's Runtime does around the
// process it launches, independent of the server it runs: the bounded tail of
// its output that explains an exit, the fingerprint of the StartRequest fields
// that reach the process, the resolution of `--set` overrides against the
// environment manager's output, and one bounded attempt to reach a listener.
package launch

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	basev1 "github.com/codefly-dev/core/generated/go/codefly/base/v1"
	runtimev1 "github.com/codefly-dev/core/generated/go/codefly/services/runtime/v1"
	"github.com/codefly-dev/core/resources"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
)

// TailLines is how much process output the agent keeps to explain an
// unexpected exit. A Python traceback is the diagnostic that matters here and
// fits well inside it.
const TailLines = 20

// TailWriter mirrors process output into a bounded ring of its most recent
// lines. An exit status alone says nothing about why the server died; the
// traceback it printed on the way out does.
type TailWriter struct {
	mu      sync.Mutex
	lines   []string
	partial string
	max     int
}

func (w *TailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	segments := strings.Split(w.partial+string(p), "\n")
	w.partial = segments[len(segments)-1]
	for _, line := range segments[:len(segments)-1] {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		w.lines = append(w.lines, line)
	}
	if len(w.lines) > w.max {
		w.lines = slices.Clone(w.lines[len(w.lines)-w.max:])
	}
	return len(p), nil
}

func (w *TailWriter) Tail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	lines := w.lines
	if strings.TrimSpace(w.partial) != "" {
		lines = append(slices.Clone(lines), w.partial)
	}
	return strings.Join(lines, "\n")
}

// NewTailWriter keeps the last max lines written to it.
func NewTailWriter(max int) *TailWriter { return &TailWriter{max: max} }

// StartInputs renders the StartRequest fields this agent turns into process
// environment: the per-service overrides of `codefly run --set`, the fixture
// selector, and the addresses of the endpoints this service depends on.
// req.Specs carries agent-specific runtime knobs and the Python agents define
// none, so it is deliberately absent — a request differing only there produces an
// identical process and must not cost a restart.
func StartInputs(req *runtimev1.StartRequest) string {
	lines := []string{fmt.Sprintf("fixture %s", req.GetFixture())}
	for _, key := range slices.Sorted(maps.Keys(req.GetOverrides())) {
		lines = append(lines, fmt.Sprintf("override %s=%s", key, req.GetOverrides()[key]))
	}
	var dependencies []string
	for _, mapping := range req.GetDependenciesNetworkMappings() {
		endpoint := mapping.GetEndpoint()
		for _, instance := range mapping.GetInstances() {
			dependencies = append(dependencies, fmt.Sprintf("dependency %s/%s/%s/%s %s %s",
				endpoint.GetModule(), endpoint.GetService(), endpoint.GetName(), endpoint.GetApi(),
				instance.GetAccess().GetKind(), instance.GetAddress()))
		}
	}
	slices.Sort(dependencies)
	return strings.Join(append(lines, dependencies...), "\n")
}

// UnresolvedDependencies returns the dependency mappings that carry no instance
// reachable from networkAccess, named module/service/endpoint. It mirrors the
// filter AddEndpoints applies, which reports nothing when a mapping contributes
// no address.
func UnresolvedDependencies(mappings []*basev1.NetworkMapping, networkAccess *basev1.NetworkAccess) []string {
	var unresolved []string
	for _, mapping := range mappings {
		if mapping == nil {
			continue
		}
		matched := false
		for _, instance := range mapping.GetInstances() {
			if instance.GetAccess().GetKind() == networkAccess.GetKind() {
				matched = true
				break
			}
		}
		if !matched {
			endpoint := mapping.GetEndpoint()
			unresolved = append(unresolved, fmt.Sprintf("%s/%s/%s",
				endpoint.GetModule(), endpoint.GetService(), endpoint.GetName()))
		}
	}
	return unresolved
}

// WithOverrides resolves the keys this agent's overrides participate in, and
// leaves every other entry exactly as the environment manager emitted it.
//
// The manager emits overrides ahead of the configuration-derived variables
// (secrets included), so a configuration would otherwise shadow a `--set`
// naming the same key: every earlier entry a current override claims is
// dropped, and the override value is appended at the end.
//
// The manager also never forgets an override. withdrawn carries, per key, how
// many stale entries an earlier start left behind; those are the first entries
// the manager emits for that key, so dropping exactly that many reveals the
// configuration value underneath — the value the service would have seen had
// the override never been set.
func WithOverrides(envs []*resources.EnvironmentVariable, overrides map[string]string, withdrawn map[string]int) []*resources.EnvironmentVariable {
	if len(overrides) == 0 && len(withdrawn) == 0 {
		return envs
	}
	remaining := maps.Clone(withdrawn)
	resolved := make([]*resources.EnvironmentVariable, 0, len(envs)+len(overrides))
	for _, env := range envs {
		if _, claimed := overrides[env.Key]; claimed {
			continue
		}
		if remaining[env.Key] > 0 {
			remaining[env.Key]--
			continue
		}
		resolved = append(resolved, env)
	}
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		resolved = append(resolved, resources.Env(key, overrides[key]))
	}
	return resolved
}

// HTTPTarget is address as the URL of its root, whether or not it carries a
// scheme.
func HTTPTarget(address string) string {
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	return strings.TrimRight(address, "/") + "/"
}

// serveClient is what HTTPAnswers probes with: one bounded attempt, and a
// redirect counts as an answer since the endpoint is serving.
var serveClient = &http.Client{
	Timeout:       time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// HTTPAnswers reports whether one GET to target got an HTTP response.
func HTTPAnswers(ctx context.Context, target string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	response, err := serveClient.Do(request)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
	return response.Body.Close()
}

// GRPCAnswers reports whether a gRPC server at address completes the HTTP/2
// handshake within one bounded attempt. The connection is ready only once the
// server's own SETTINGS frame arrives, which an engine's proxy accepting the
// port on the server's behalf cannot send.
func GRPCAnswers(ctx context.Context, address string) error {
	if _, hostPort, found := strings.Cut(address, "://"); found {
		address = hostPort
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn.Connect()
	for {
		state := conn.GetState()
		if state == connectivity.Ready {
			return nil
		}
		if !conn.WaitForStateChange(ctx, state) {
			return fmt.Errorf("no gRPC handshake at %s (%s)", address, state)
		}
	}
}
