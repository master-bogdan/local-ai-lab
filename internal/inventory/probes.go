package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ErrLoopbackOnly reports discovery targets that are not numeric loopback addresses.
var ErrLoopbackOnly = errors.New("endpoint must be a numeric loopback address")

// NewOllamaProbe returns a read-only probe that verifies a loopback Ollama
// server, lists its local models and verifies the selected model's tool
// capabilities through /api/show. It never dials a non-loopback endpoint and
// never follows redirects: redirect responses are always rejected, even when
// an injected client would follow them. Models whose tags or show facts carry
// remote_host or remote_model are rejected as non-local.
func NewOllamaProbe(client *http.Client) Probe {
	secure := client
	if secure == nil {
		secure = &http.Client{}
	}
	guarded := *secure
	// Redirects are always rejected: a permissive injected redirect policy
	// cannot loosen the loopback-only guarantee.
	guarded.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirect responses are not followed")
	}
	if guarded.Timeout == 0 {
		guarded.Timeout = 5 * time.Second
	}
	return func(ctx context.Context, request ProbeRequest) (ProbeResult, error) {
		base, err := loopbackBaseURL(request.Endpoint)
		if err != nil {
			return ProbeResult{}, err
		}
		var versionBody struct {
			Version string `json:"version"`
		}
		if err := probeOllamaJSON(ctx, &guarded, http.MethodGet, base+"/api/version", nil, &versionBody); err != nil {
			return ProbeResult{}, fmt.Errorf("verify Ollama version: %w", err)
		}
		var tagsBody struct {
			Models []struct {
				Name        string `json:"name"`
				RemoteHost  string `json:"remote_host"`
				RemoteModel string `json:"remote_model"`
			} `json:"models"`
		}
		if err := probeOllamaJSON(ctx, &guarded, http.MethodGet, base+"/api/tags", nil, &tagsBody); err != nil {
			return ProbeResult{}, fmt.Errorf("verify Ollama model list: %w", err)
		}
		models := make([]string, 0, len(tagsBody.Models))
		for _, model := range tagsBody.Models {
			// Remote models are not local and are rejected from the listing.
			if model.Name != "" && model.RemoteHost == "" && model.RemoteModel == "" {
				models = append(models, model.Name)
			}
		}
		result := ProbeResult{
			Found:    true,
			Identity: "ollama@" + request.Endpoint,
			Version:  versionBody.Version,
			Models:   models,
		}
		if request.Model != "" {
			installed, tools, err := verifyModelCapabilities(ctx, &guarded, base, request.Model)
			if err != nil {
				return ProbeResult{}, err
			}
			result.Tools = tools
			if !installed {
				// The selected model failed show verification (missing or
				// remote), so it must never count as a local model.
				result.Models = withoutModel(result.Models, request.Model)
			}
		}
		return result, nil
	}
}

// verifyModelCapabilities verifies the selected installed model through the
// read-only /api/show endpoint. It reports whether the model is installed as a
// non-remote model and whether its capabilities include tools. A 404 means the
// model is not installed, which fails closed without failing discovery; any
// other transport or status failure is returned so the caller can fail closed.
func verifyModelCapabilities(ctx context.Context, client *http.Client, base, model string) (installed, tools bool, err error) {
	var body struct {
		Capabilities []string `json:"capabilities"`
		RemoteHost   string   `json:"remote_host"`
		RemoteModel  string   `json:"remote_model"`
	}
	err = probeOllamaJSON(ctx, client, http.MethodPost, base+"/api/show", map[string]string{"name": model}, &body)
	if err != nil {
		var status *statusError
		if errors.As(err, &status) && status.status == http.StatusNotFound {
			return false, false, nil
		}
		return false, false, err
	}
	if body.RemoteHost != "" || body.RemoteModel != "" {
		return false, false, nil
	}
	for _, capability := range body.Capabilities {
		if capability == "tools" {
			return true, true, nil
		}
	}
	return true, false, nil
}

func withoutModel(models []string, model string) []string {
	filtered := make([]string, 0, len(models))
	for _, name := range models {
		if name != model {
			filtered = append(filtered, name)
		}
	}
	return filtered
}

// NewExecutableProbe returns a read-only probe that verifies a personal
// executable exists as a regular file with an execute permission bit.
// NewExecutableProbe returns a read-only probe that verifies a regular
// executable file. For the Codex component it additionally verifies a
// supported official @openai/codex npm installation without executing
// anything: the resolved launcher must be the package's declared bin entry
// <root>/@openai/codex/bin/codex.js, the platform package must match the
// current OS and architecture with its versioned release, and the native
// executable for the current Rust target triple must exist. Any other
// executable stays found but not compatible, so reuse fails closed.
func NewExecutableProbe() Probe {
	return func(_ context.Context, request ProbeRequest) (ProbeResult, error) {
		if request.Path == "" {
			return ProbeResult{}, errors.New("executable path is required")
		}
		info, err := os.Stat(request.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ProbeResult{}, nil
			}
			return ProbeResult{}, err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return ProbeResult{}, nil
		}
		if request.Component == ComponentCodex {
			if version, compatible := verifyCodexInstall(request.Path); compatible {
				return ProbeResult{Found: true, Identity: request.Path, Version: version, Compatible: true}, nil
			}
			return ProbeResult{Found: true, Identity: request.Path}, nil
		}
		return ProbeResult{Found: true, Identity: request.Path}, nil
	}
}

// codexPackageJSON is the subset of an npm package manifest that the Codex
// compatibility check relies on.
type codexPackageJSON struct {
	Name    string            `json:"name"`
	Version string            `json:"version"`
	Bin     map[string]string `json:"bin"`
	OS      []string          `json:"os"`
	CPU     []string          `json:"cpu"`
}

// codexNpmPlatform maps the current platform onto the npm distribution
// platform suffix and the native Rust target triple used by the official
// @openai/codex package. Platforms outside this map are unsupported and the
// probe fails closed.
func codexNpmPlatform() (string, string, bool) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "linux-x64", "x86_64-unknown-linux-musl", true
	case "linux/arm64":
		return "linux-arm64", "aarch64-unknown-linux-musl", true
	case "darwin/amd64":
		return "darwin-x64", "x86_64-apple-darwin", true
	case "darwin/arm64":
		return "darwin-arm64", "aarch64-apple-darwin", true
	}
	return "", "", false
}

func readCodexPackageJSON(path string) (codexPackageJSON, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return codexPackageJSON{}, err
	}
	if !info.Mode().IsRegular() {
		return codexPackageJSON{}, errors.New("package manifest is not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return codexPackageJSON{}, err
	}
	var pkg codexPackageJSON
	if err := json.Unmarshal(data, &pkg); err != nil {
		return codexPackageJSON{}, err
	}
	return pkg, nil
}

// validNumericSemver reports whether value is a well-formed numeric
// major.minor.patch release triple. Version strings with a leading "v" or
// fewer than three numeric components are rejected so the probe fails closed.
func validNumericSemver(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, character := range part {
			if character < '0' || character > '9' {
				return false
			}
		}
	}
	return true
}

// verifyCodexInstall checks read-only that path resolves to a supported
// official @openai/codex npm installation. It never executes user-supplied
// programs; every metadata mismatch, missing file or unsupported platform
// fails closed.
func verifyCodexInstall(path string) (string, bool) {
	platform, triple, ok := codexNpmPlatform()
	if !ok {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	resolvedInfo, err := os.Stat(resolved)
	if err != nil || !resolvedInfo.Mode().IsRegular() {
		return "", false
	}
	if filepath.Base(resolved) != "codex.js" || filepath.Base(filepath.Dir(resolved)) != "bin" {
		return "", false
	}
	pkgDir := filepath.Dir(filepath.Dir(resolved))
	if filepath.Base(pkgDir) != "codex" || filepath.Base(filepath.Dir(pkgDir)) != "@openai" {
		return "", false
	}
	root, err := readCodexPackageJSON(filepath.Join(pkgDir, "package.json"))
	if err != nil || root.Name != "@openai/codex" || !validNumericSemver(root.Version) {
		return "", false
	}
	launcher, declared := root.Bin["codex"]
	if !declared || launcher == "" {
		return "", false
	}
	if filepath.Clean(filepath.Join(pkgDir, launcher)) != filepath.Clean(resolved) {
		return "", false
	}
	platformPkgDir := filepath.Join(pkgDir, "node_modules", "@openai", "codex-"+platform)
	platformPkg, err := readCodexPackageJSON(filepath.Join(platformPkgDir, "package.json"))
	if err != nil {
		return "", false
	}
	if platformPkg.Name != "@openai/codex" {
		return "", false
	}
	if platformPkg.Version != root.Version+"-"+platform ||
		!validNumericSemver(strings.TrimSuffix(platformPkg.Version, "-"+platform)) {
		return "", false
	}
	if !slices.Contains(platformPkg.OS, runtime.GOOS) {
		return "", false
	}
	if !slices.Contains(platformPkg.CPU, strings.TrimPrefix(platform, runtime.GOOS+"-")) {
		return "", false
	}
	nativeInfo, err := os.Stat(filepath.Join(platformPkgDir, "vendor", triple, "bin", "codex"))
	if err != nil || !nativeInfo.Mode().IsRegular() || nativeInfo.Mode().Perm()&0o111 == 0 {
		return "", false
	}
	return root.Version, true
}

func probeOllamaJSON(ctx context.Context, client *http.Client, method, url string, body any, target any) error {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(payload))
	}
	request, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &statusError{status: response.StatusCode}
	}
	if target == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(target)
}

// statusError reports a non-200 response status so callers can distinguish
// expected missing models (404) from unexpected failures.
type statusError struct{ status int }

func (e *statusError) Error() string { return fmt.Sprintf("unexpected status %d", e.status) }

// loopbackBaseURL converts an explicit host:port endpoint into a base URL only
// when the host is a numeric loopback address. Names, zones, IPv4-mapped IPv6,
// unspecified and remote addresses are rejected before any request is made.
func loopbackBaseURL(endpoint string) (string, error) {
	host, portText := endpoint, ""
	if strings.HasPrefix(endpoint, "[") {
		closing := strings.Index(endpoint, "]")
		if closing < 0 {
			return "", ErrLoopbackOnly
		}
		remainder := endpoint[closing+1:]
		if !strings.HasPrefix(remainder, ":") {
			return "", ErrLoopbackOnly
		}
		host, portText = endpoint[1:closing], remainder[1:]
	} else if cutHost, cutPort, found := strings.Cut(endpoint, ":"); found {
		host, portText = cutHost, cutPort
	}
	if !validLoopbackPort(portText) {
		return "", errors.New("endpoint port must be an explicit decimal number between 1 and 65535")
	}
	address, err := netip.ParseAddr(host)
	if err != nil || address.Is4In6() || address.Zone() != "" || !address.IsLoopback() {
		return "", ErrLoopbackOnly
	}
	return "http://" + net.JoinHostPort(address.String(), portText), nil
}

func validLoopbackPort(portText string) bool {
	if portText == "" {
		return false
	}
	port := 0
	for _, character := range portText {
		if character < '0' || character > '9' {
			return false
		}
		port = port*10 + int(character-'0')
		if port > 65535 {
			return false
		}
	}
	return port >= 1
}
