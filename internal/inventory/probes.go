package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"
)

// ErrLoopbackOnly reports discovery targets that are not numeric loopback addresses.
var ErrLoopbackOnly = errors.New("endpoint must be a numeric loopback address")

// NewOllamaProbe returns a read-only probe that verifies a loopback Ollama
// server and lists its local models. It never dials a non-loopback endpoint
// and never follows redirects. A nil client selects a timeout-bound client
// that rejects redirect responses; an injected client keeps its own transport,
// and a missing redirect policy is tightened to reject redirects.
func NewOllamaProbe(client *http.Client) Probe {
	secure := client
	if secure == nil {
		secure = &http.Client{}
	}
	guarded := *secure
	if guarded.CheckRedirect == nil {
		guarded.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("redirect responses are not followed")
		}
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
		if err := probeOllamaJSON(ctx, &guarded, base+"/api/version", &versionBody); err != nil {
			return ProbeResult{}, fmt.Errorf("verify Ollama version: %w", err)
		}
		var tagsBody struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := probeOllamaJSON(ctx, &guarded, base+"/api/tags", &tagsBody); err != nil {
			return ProbeResult{}, fmt.Errorf("verify Ollama model list: %w", err)
		}
		models := make([]string, 0, len(tagsBody.Models))
		for _, model := range tagsBody.Models {
			if model.Name != "" {
				models = append(models, model.Name)
			}
		}
		return ProbeResult{
			Found:    true,
			Identity: "ollama@" + request.Endpoint,
			Version:  versionBody.Version,
			Models:   models,
		}, nil
	}
}

// NewExecutableProbe returns a read-only probe that verifies a personal
// executable exists as a regular file with an execute permission bit.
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
		return ProbeResult{Found: true, Identity: request.Path}, nil
	}
}

func probeOllamaJSON(ctx context.Context, client *http.Client, url string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", response.StatusCode)
	}
	if target == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(target)
}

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
