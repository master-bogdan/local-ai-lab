package command

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/distribution"
	"github.com/master-bogdan/local-ai-lab/internal/ui"
)

type recordingTransport struct {
	calls     int
	responder func(*http.Request) (*http.Response, error)
}

func (t *recordingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.calls++
	if t.responder != nil {
		return t.responder(request)
	}
	return nil, errors.New("transport must not be dialed")
}

func pathResponder(routes map[string]func(*http.Request) (*http.Response, error)) func(*http.Request) (*http.Response, error) {
	return func(request *http.Request) (*http.Response, error) {
		if route, ok := routes[request.URL.Path]; ok {
			return route(request)
		}
		return staticResponse(http.StatusNotFound, `{}`, nil)(request)
	}
}

func staticResponse(status int, body string, header http.Header) func(*http.Request) (*http.Response, error) {
	return func(request *http.Request) (*http.Response, error) {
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

func TestEngineDiscover_Regression(t *testing.T) {
	ctx := context.Background()

	t.Run("valid_endpoint", func(t *testing.T) {
		transport := &recordingTransport{
			responder: pathResponder(map[string]func(*http.Request) (*http.Response, error){
				"/api/version": staticResponse(http.StatusOK, `{"version":"0.9.9"}`, nil),
				"/api/tags":    staticResponse(http.StatusOK, `{"models":[{"name":"qwen3.5:4b"}]}`, nil),
			}),
		}
		client := &http.Client{Transport: transport}
		runner := NewRunner("", "", distribution.UserLayout(t.TempDir(), "linux", nil), "test", "test", ui.NewTerminal(bytes.NewBuffer(nil), &bytes.Buffer{}))

		err := runner.engineDiscover(ctx, "127.0.0.1:11434", client)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
