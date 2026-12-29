package inventory

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

type recordingTransport struct {
	mu        sync.Mutex
	urls      []string
	bodies    []string
	responder func(*http.Request) (*http.Response, error)
}

func (t *recordingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.urls = append(t.urls, request.URL.String())
	body := ""
	if request.Body != nil {
		payload, err := io.ReadAll(request.Body)
		if err != nil {
			t.mu.Unlock()
			return nil, err
		}
		body = string(payload)
	}
	t.bodies = append(t.bodies, request.Method+" "+body)
	t.mu.Unlock()
	return t.responder(request)
}

func (t *recordingTransport) recorded() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.urls...)
}

func (t *recordingTransport) recordedRequests() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.bodies...)
}

// pathResponder routes a request by its URL path so a single transport can
// serve the version, tags and show endpoints with distinct bodies.
func pathResponder(routes map[string]func(*http.Request) (*http.Response, error)) func(*http.Request) (*http.Response, error) {
	return func(request *http.Request) (*http.Response, error) {
		if route, ok := routes[request.URL.Path]; ok {
			return route(request)
		}
		return staticResponse(http.StatusNotFound, `{}`, nil)(request)
	}
}

func staticResponse(status int, body string, header http.Header) func(*http.Request) (*http.Response, error) {
	return func(*http.Request) (*http.Response, error) {
		if header == nil {
			header = http.Header{}
		}
		return &http.Response{
			Status:     http.StatusText(status),
			StatusCode: status,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
}

func TestOllamaProbeRejectsNonLoopbackEndpoints(t *testing.T) {
	transport := &recordingTransport{
		responder: func(*http.Request) (*http.Response, error) {
			return nil, errors.New("transport must not be called for non-loopback endpoints")
		},
	}
	probe := NewOllamaProbe(&http.Client{Transport: transport})

	for _, endpoint := range []string{
		"",
		"not-an-endpoint",
		"127.0.0.1",
		"127.0.0.1:",
		"127.0.0.1:0",
		"127.0.0.1:65536",
		"localhost:11434",
		"0.0.0.0:11434",
		"192.168.1.10:11434",
		"[::ffff:7f00:1]:2",
		"[::ffff:127.0.0.1]:11434",
		"[fe80::1%eth0]:11434",
		"[::1]",
		"http://127.0.0.1:11434",
	} {
		result, err := probe(context.Background(), ProbeRequest{
			Component: ComponentOllama, Endpoint: endpoint,
		})
		if err == nil {
			t.Fatalf("endpoint %q returned result %#v", endpoint, result)
		}
		if !reflect.DeepEqual(result, ProbeResult{}) {
			t.Fatalf("endpoint %q returned non-zero result %#v", endpoint, result)
		}
	}
	if recorded := transport.recorded(); len(recorded) != 0 {
		t.Fatalf("non-loopback endpoints reached the transport: %#v", recorded)
	}
}

func TestOllamaProbeVerifiesLoopbackServerAndListsModels(t *testing.T) {
	for _, endpoint := range []string{"127.0.0.1:11434", "127.0.0.1:021", "[::1]:9000"} {
		transport := &recordingTransport{
			responder: staticResponse(http.StatusOK, `{"version":"0.9.9","models":[{"name":"qwen3.5:4b"},{"name":"qwen3.5:0.8b"},{"name":""}]}`, nil),
		}
		probe := NewOllamaProbe(&http.Client{Transport: transport})

		result, err := probe(context.Background(), ProbeRequest{Component: ComponentOllama, Endpoint: endpoint})
		if err != nil {
			t.Fatalf("endpoint %q: %v", endpoint, err)
		}
		if !result.Found || result.Version != "0.9.9" {
			t.Fatalf("endpoint %q result = %#v", endpoint, result)
		}
		if len(result.Models) != 2 || result.Models[0] != "qwen3.5:4b" || result.Models[1] != "qwen3.5:0.8b" {
			t.Fatalf("endpoint %q models = %#v", endpoint, result.Models)
		}
		for _, url := range transport.recorded() {
			if !strings.HasPrefix(url, "http://127.0.0.1:") && !strings.HasPrefix(url, "http://[::1]:") {
				t.Fatalf("endpoint %q dialed non-loopback URL %q", endpoint, url)
			}
		}
	}
}

func TestOllamaProbeDoesNotFollowRedirects(t *testing.T) {
	transport := &recordingTransport{
		responder: staticResponse(http.StatusFound, "", http.Header{"Location": []string{"http://192.168.1.1:9999/api/version"}}),
	}
	probe := NewOllamaProbe(&http.Client{Transport: transport})

	result, err := probe(context.Background(), ProbeRequest{
		Component: ComponentOllama, Endpoint: "127.0.0.1:11434",
	})
	if err == nil {
		t.Fatalf("redirect was followed into result %#v", result)
	}
	if recorded := transport.recorded(); len(recorded) != 1 {
		t.Fatalf("transport calls = %#v, want exactly the loopback request", recorded)
	}
}

func TestOllamaProbeSurfacesTransportAndStatusFailures(t *testing.T) {
	failing := NewOllamaProbe(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})})
	if _, err := failing(context.Background(), ProbeRequest{
		Component: ComponentOllama, Endpoint: "127.0.0.1:11434",
	}); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("transport failure error = %v", err)
	}

	unhealthy := NewOllamaProbe(&http.Client{Transport: &recordingTransport{
		responder: staticResponse(http.StatusInternalServerError, "boom", nil),
	}})
	if _, err := unhealthy(context.Background(), ProbeRequest{
		Component: ComponentOllama, Endpoint: "127.0.0.1:11434",
	}); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("status failure error = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestExecutableProbeVerifiesRegularExecutableFiles(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "codex")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := NewExecutableProbe()

	result, err := probe(context.Background(), ProbeRequest{Component: ComponentCodex, Path: executable})
	if err != nil || !result.Found {
		t.Fatalf("executable result = %#v, err = %v", result, err)
	}
	for _, path := range []string{plain, filepath.Join(dir, "missing"), dir} {
		result, err := probe(context.Background(), ProbeRequest{Component: ComponentCodex, Path: path})
		if err != nil {
			t.Fatalf("path %q: %v", path, err)
		}
		if result.Found {
			t.Fatalf("path %q was reported as found: %#v", path, result)
		}
	}
	if _, err := probe(context.Background(), ProbeRequest{Component: ComponentCodex}); err == nil {
		t.Fatal("empty executable path returned no error")
	}
}

func TestDiscoveryPropagatesObservedModels(t *testing.T) {
	got, err := Discover(context.Background(), DiscoveryInput{
		Endpoint:   "127.0.0.1:11434",
		Candidates: []Candidate{{Component: ComponentOllama, Path: "127.0.0.1:11434"}},
		Probes: map[Component]Probe{
			ComponentOllama: func(context.Context, ProbeRequest) (ProbeResult, error) {
				return ProbeResult{Found: true, Identity: "ollama@127.0.0.1:11434", Models: []string{"qwen3.5:0.8b"}}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(got.Copies) != 1 {
		t.Fatalf("copies = %#v", got.Copies)
	}
	if len(got.Copies[0].Models) != 1 || got.Copies[0].Models[0] != "qwen3.5:0.8b" {
		t.Fatalf("models were not propagated: %#v", got.Copies[0])
	}
}

func TestOllamaProbeRejectsRedirectsEvenWithPermissiveInjectedClient(t *testing.T) {
	transport := &recordingTransport{
		responder: staticResponse(http.StatusFound, "", http.Header{"Location": []string{"http://192.168.1.1:9999/api/version"}}),
	}
	permissive := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return nil },
	}
	probe := NewOllamaProbe(permissive)

	if _, err := probe(context.Background(), ProbeRequest{
		Component: ComponentOllama, Endpoint: "127.0.0.1:11434",
	}); err == nil {
		t.Fatal("permissive injected client followed a redirect")
	}
	if recorded := transport.recorded(); len(recorded) != 1 {
		t.Fatalf("transport calls = %#v, want exactly the loopback request", recorded)
	}
}

func TestOllamaProbeRejectsRemoteModelsFromTagsAndShow(t *testing.T) {
	transport := &recordingTransport{
		responder: pathResponder(map[string]func(*http.Request) (*http.Response, error){
			"/api/version": staticResponse(http.StatusOK, `{"version":"0.9.9"}`, nil),
			"/api/tags":    staticResponse(http.StatusOK, `{"models":[{"name":"qwen3.5:4b"},{"name":"remote-tagged","remote_host":"example.invalid"},{"name":"remote-model","remote_model":"source:large"}]}`, nil),
			"/api/show":    staticResponse(http.StatusOK, `{"capabilities":["completion","tools"],"remote_host":"example.invalid"}`, nil),
		}),
	}
	probe := NewOllamaProbe(&http.Client{Transport: transport})

	result, err := probe(context.Background(), ProbeRequest{
		Component: ComponentOllama, Endpoint: "127.0.0.1:11434", Model: "qwen3.5:4b",
	})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	// The selected model's show facts carry remote_host, so it is rejected as
	// non-local even though its tags entry looked clean, and the remote tags
	// entries never appear in the listing.
	if len(result.Models) != 0 {
		t.Fatalf("models = %#v, want remote models rejected", result.Models)
	}
	if result.Tools {
		t.Fatal("remote selected model was reported as tool-capable")
	}
}

func TestOllamaProbeVerifiesSelectedModelCapabilities(t *testing.T) {
	testCases := []struct {
		name         string
		model        string
		showStatus   int
		showBody     string
		wantTools    bool
		wantInModels bool
	}{
		{
			name: "tools capability", model: "qwen3.5:4b", showStatus: http.StatusOK,
			showBody: `{"capabilities":["completion","tools"]}`, wantTools: true, wantInModels: true,
		},
		{
			name: "without tools", model: "qwen3.5:4b", showStatus: http.StatusOK,
			showBody: `{"capabilities":["completion"]}`, wantTools: false, wantInModels: true,
		},
		{
			name: "missing model", model: "not-installed", showStatus: http.StatusNotFound,
			showBody: `{"error":"model not found"}`, wantTools: false, wantInModels: false,
		},
		{
			name: "remote show facts", model: "qwen3.5:4b", showStatus: http.StatusOK,
			showBody: `{"capabilities":["completion","tools"],"remote_model":"source:large"}`, wantTools: false, wantInModels: false,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			transport := &recordingTransport{
				responder: pathResponder(map[string]func(*http.Request) (*http.Response, error){
					"/api/version": staticResponse(http.StatusOK, `{"version":"0.9.9"}`, nil),
					"/api/tags":    staticResponse(http.StatusOK, `{"models":[{"name":"qwen3.5:4b"}]}`, nil),
					"/api/show":    staticResponse(testCase.showStatus, testCase.showBody, nil),
				}),
			}
			probe := NewOllamaProbe(&http.Client{Transport: transport})

			result, err := probe(context.Background(), ProbeRequest{
				Component: ComponentOllama, Endpoint: "127.0.0.1:11434", Model: testCase.model,
			})
			if err != nil {
				t.Fatalf("probe: %v", err)
			}
			if result.Tools != testCase.wantTools {
				t.Fatalf("tools = %v, want %v", result.Tools, testCase.wantTools)
			}
			if got := slices.Contains(result.Models, testCase.model); got != testCase.wantInModels {
				t.Fatalf("models = %#v, want selected model %q present=%v", result.Models, testCase.model, testCase.wantInModels)
			}
		})
	}
}

func TestOllamaProbeShowRequestCarriesSelectedModelName(t *testing.T) {
	transport := &recordingTransport{
		responder: pathResponder(map[string]func(*http.Request) (*http.Response, error){
			"/api/version": staticResponse(http.StatusOK, `{"version":"0.9.9"}`, nil),
			"/api/tags":    staticResponse(http.StatusOK, `{"models":[{"name":"qwen3.5:4b"}]}`, nil),
			"/api/show":    staticResponse(http.StatusOK, `{"capabilities":["completion","tools"]}`, nil),
		}),
	}
	probe := NewOllamaProbe(&http.Client{Transport: transport})

	if _, err := probe(context.Background(), ProbeRequest{
		Component: ComponentOllama, Endpoint: "127.0.0.1:11434", Model: "qwen3.5:4b",
	}); err != nil {
		t.Fatalf("probe: %v", err)
	}
	var showRequest string
	for _, request := range transport.recordedRequests() {
		if strings.HasPrefix(request, "POST ") {
			showRequest = request
		}
	}
	if showRequest != `POST {"name":"qwen3.5:4b"}` {
		t.Fatalf("show request = %q, want the selected model name in the JSON body", showRequest)
	}
}
