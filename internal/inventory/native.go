package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// DiscoverNative performs a read-only discovery of a native Ollama installation.
func DiscoverNative(ctx context.Context, in NativeInput) (NativeReport, error) {
	endpoint := in.Endpoint
	if endpoint == "" {
		endpoint = "127.0.0.1:11434"
	}

	base, err := loopbackBaseURL(endpoint)
	if err != nil {
		return NativeReport{}, err
	}

	// Create a guarded, bounded client to prevent mutations to the caller's client
	// and ensure loopback-only behavior.
	client := in.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	guarded := *client
	if t, ok := client.Transport.(*http.Transport); ok {
		newT := t.Clone()
		newT.Proxy = nil
		guarded.Transport = newT
	}
	guarded.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirect responses are not followed")
	}
	if guarded.Timeout == 0 {
		guarded.Timeout = 5 * time.Second
	}

	// Perform CLI inspection before any requests.
	cliPath := in.CLIPath
	cliExists := false
	ownership := Ownership("")
	if cliPath != "" && filepath.IsAbs(cliPath) {
		info, err := os.Stat(cliPath)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			cliExists = true
			ownership = OwnershipExternal
			if in.ManagedPath != "" && in.ManagedSHA256 != "" && cliPath == in.ManagedPath {
				evalPath, err := filepath.EvalSymlinks(cliPath)
				if err == nil && evalPath == cliPath {
					hash, err := computeSHA256(cliPath)
					if err == nil && hash == in.ManagedSHA256 {
						ownership = OwnershipManaged
					}
				}
			}
		}
	}
	if !cliExists {
		cliPath = ""
	}

	var versionBody struct {
		Version string `json:"version"`
	}
	err = probeOllamaJSON(ctx, &guarded, http.MethodGet, base+"/api/version", nil, &versionBody)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			report := NativeReport{
				Endpoint: endpoint,
				CLIPath:  cliPath,
			}
			if cliExists {
				report.Status = "stopped"
				report.Recommendation = "start"
			} else {
				report.Status = "missing"
				report.Recommendation = "install"
			}
			report.Ownership = ownership
			return report, nil
		}
		return NativeReport{}, fmt.Errorf("verify Ollama version: %w", err)
	}

	if !validNumericSemver(versionBody.Version) {
		return NativeReport{}, errors.New("invalid ollama version")
	}

	var tagsBody struct {
		Models []struct {
			Name        string `json:"name"`
			RemoteHost  string `json:"remote_host"`
			RemoteModel string `json:"remote_model"`
		} `json:"models"`
	}
	err = probeOllamaJSON(ctx, &guarded, http.MethodGet, base+"/api/tags", nil, &tagsBody)
	if err != nil {
		return NativeReport{}, fmt.Errorf("verify Ollama model list: %w", err)
	}

	if tagsBody.Models == nil {
		return NativeReport{}, errors.New("invalid ollama model list")
	}

	tagMap := make(map[string]struct{})
	for _, m := range tagsBody.Models {
		if m.RemoteHost != "" || m.RemoteModel != "" {
			continue
		}
		name := m.Name
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ":cloud") || strings.HasSuffix(lower, "-cloud") {
			continue
		}
		if name != "" {
			tagMap[name] = struct{}{}
		}
	}

	models := make([]string, 0, len(tagMap))
	for name := range tagMap {
		models = append(models, name)
	}
	sort.Strings(models)

	return NativeReport{
		Endpoint:       endpoint,
		Version:        versionBody.Version,
		Status:         "running",
		Recommendation: "reuse",
		Models:         models,
		Ownership:      ownership,
		CLIPath:        cliPath,
	}, nil
}

func computeSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
