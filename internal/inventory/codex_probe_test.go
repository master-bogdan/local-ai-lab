package inventory

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const codexTestVersion = "0.180.0"

// codexLayout describes a synthetic official @openai/codex npm installation.
type codexLayout struct {
	link        string // symlink used as the probe input
	launcher    string // <pkg>/bin/codex.js
	rootPkg     string // <pkg>/package.json
	platformPkg string // platform package.json
	native      string // vendor/<triple>/bin/codex
	trapMarker  string // file the launcher would create if ever executed
}

func writeCodexFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// newCodexLayout writes a minimal but complete official npm layout for the
// given npm platform suffix and native Rust triple.
func newCodexLayout(t *testing.T, platform, triple string) codexLayout {
	t.Helper()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "node_modules", "@openai", "codex")
	arch := platform[strings.Index(platform, "-")+1:]
	trapMarker := filepath.Join(root, "trap-marker")
	writeCodexFile(t, filepath.Join(pkgDir, "bin", "codex.js"), "#!/bin/sh\ntouch "+trapMarker+"\n", 0o700)
	writeCodexFile(t, filepath.Join(pkgDir, "package.json"),
		`{"name":"@openai/codex","version":"`+codexTestVersion+`","bin":{"codex":"bin/codex.js"}}`, 0o600)
	platformPkgDir := filepath.Join(pkgDir, "node_modules", "@openai", "codex-"+platform)
	writeCodexFile(t, filepath.Join(platformPkgDir, "package.json"),
		`{"name":"@openai/codex","version":"`+codexTestVersion+`-`+platform+`","os":["`+runtime.GOOS+`"],"cpu":["`+arch+`"]}`, 0o600)
	writeCodexFile(t, filepath.Join(platformPkgDir, "vendor", triple, "bin", "codex"), "native", 0o700)
	link := filepath.Join(root, "usr", "local", "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(pkgDir, "bin", "codex.js"), link); err != nil {
		t.Fatal(err)
	}
	return codexLayout{
		link:        link,
		launcher:    filepath.Join(pkgDir, "bin", "codex.js"),
		rootPkg:     filepath.Join(pkgDir, "package.json"),
		platformPkg: filepath.Join(platformPkgDir, "package.json"),
		native:      filepath.Join(platformPkgDir, "vendor", triple, "bin", "codex"),
		trapMarker:  trapMarker,
	}
}

func (l codexLayout) probe(t *testing.T, path string) ProbeResult {
	t.Helper()
	result, err := NewExecutableProbe()(context.Background(), ProbeRequest{Component: ComponentCodex, Path: path})
	if err != nil {
		t.Fatalf("probe %q: %v", path, err)
	}
	return result
}

func assertNoTrap(t *testing.T, layout codexLayout) {
	t.Helper()
	if _, err := os.Stat(layout.trapMarker); err == nil {
		t.Fatal("probe executed the launcher: trap marker was created")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestExecutableProbeVerifiesCodexNpmInstall(t *testing.T) {
	platform, triple, ok := codexNpmPlatform()
	if !ok {
		t.Skipf("platform %s/%s is not a supported Codex install", runtime.GOOS, runtime.GOARCH)
	}
	layout := newCodexLayout(t, platform, triple)
	for _, path := range []string{layout.link, layout.launcher} {
		result := layout.probe(t, path)
		if !result.Found || !result.Compatible || result.Version != codexTestVersion {
			t.Fatalf("probe %q = %#v", path, result)
		}
	}
	assertNoTrap(t, layout)
}

func TestExecutableProbeCodexRejectsUnsupportedLayouts(t *testing.T) {
	platform, triple, hostOK := codexNpmPlatform()
	if !hostOK {
		platform, triple = "linux-x64", "x86_64-unknown-linux-musl"
	}
	cases := []struct {
		name   string
		mutate func(t *testing.T, layout codexLayout)
	}{
		{"executability alone", func(t *testing.T, layout codexLayout) {
			if err := os.Remove(layout.link); err != nil {
				t.Fatal(err)
			}
			writeCodexFile(t, layout.link, "#!/bin/sh\n", 0o700)
		}},
		{"malformed root metadata", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.rootPkg, `{"name":`, 0o600)
		}},
		{"unrelated package name", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.rootPkg,
				`{"name":"@someone/codex","version":"`+codexTestVersion+`","bin":{"codex":"bin/codex.js"}}`, 0o600)
		}},
		{"missing root metadata", func(t *testing.T, layout codexLayout) {
			if err := os.Remove(layout.rootPkg); err != nil {
				t.Fatal(err)
			}
		}},
		{"undeclared bin entry", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.rootPkg,
				`{"name":"@openai/codex","version":"`+codexTestVersion+`","bin":{"other":"bin/codex.js"}}`, 0o600)
		}},
		{"bin entry points elsewhere", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.rootPkg,
				`{"name":"@openai/codex","version":"`+codexTestVersion+`","bin":{"codex":"bin/other.js"}}`, 0o600)
		}},
		{"missing platform package", func(t *testing.T, layout codexLayout) {
			if err := os.Remove(layout.platformPkg); err != nil {
				t.Fatal(err)
			}
		}},
		{"platform version mismatch", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.platformPkg,
				`{"name":"@openai/codex","version":"0.1.0-`+platform+`","os":["`+runtime.GOOS+`"]}`, 0o600)
		}},
		{"platform package name mismatch", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.platformPkg,
				`{"name":"@someone/codex","version":"`+codexTestVersion+`-`+platform+`","os":["`+runtime.GOOS+`"],"cpu":["x64"]}`, 0o600)
		}},
		{"root version with leading v", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.rootPkg,
				`{"name":"@openai/codex","version":"v`+codexTestVersion+`","bin":{"codex":"bin/codex.js"}}`, 0o600)
		}},
		{"root version missing patch component", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.rootPkg,
				`{"name":"@openai/codex","version":"`+codexTestVersion[:len(codexTestVersion)-2]+`","bin":{"codex":"bin/codex.js"}}`, 0o600)
		}},
		{"platform OS mismatch", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.platformPkg,
				`{"name":"@openai/codex","version":"`+codexTestVersion+`-`+platform+`","os":["plan9"],"cpu":["x64"]}`, 0o600)
		}},
		{"platform CPU mismatch", func(t *testing.T, layout codexLayout) {
			writeCodexFile(t, layout.platformPkg,
				`{"name":"@openai/codex","version":"`+codexTestVersion+`-`+platform+`","os":["`+runtime.GOOS+`"],"cpu":["mips"]}`, 0o600)
		}},
		{"wrong platform package name", func(t *testing.T, layout codexLayout) {
			platformDir := filepath.Dir(filepath.Dir(layout.platformPkg))
			if err := os.Rename(platformDir, filepath.Join(filepath.Dir(platformDir), "codex-wrongarch")); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing native executable", func(t *testing.T, layout codexLayout) {
			if err := os.Remove(layout.native); err != nil {
				t.Fatal(err)
			}
		}},
		{"non-executable native executable", func(t *testing.T, layout codexLayout) {
			if err := os.Chmod(layout.native, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"launcher replaced by plain file", func(t *testing.T, layout codexLayout) {
			if err := os.Remove(layout.link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(layout.native, layout.link); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			layout := newCodexLayout(t, platform, triple)
			testCase.mutate(t, layout)
			result := layout.probe(t, layout.link)
			if !result.Found {
				t.Fatalf("expected the executable to stay found: %#v", result)
			}
			if result.Compatible {
				t.Fatalf("unsupported layout reported compatible: %#v", result)
			}
			assertNoTrap(t, layout)
		})
	}
}

func TestExecutableProbeCodexRealInstall(t *testing.T) {
	const realCodex = "/usr/local/bin/codex"
	if _, err := os.Stat(realCodex); err != nil {
		t.Skip(realCodex + " is not installed")
	}
	result, err := NewExecutableProbe()(context.Background(), ProbeRequest{Component: ComponentCodex, Path: realCodex})
	if err != nil {
		t.Fatalf("probe %s: %v", realCodex, err)
	}
	if !result.Found || !result.Compatible || result.Version == "" {
		t.Fatalf("real Codex install was not verified: %#v", result)
	}
}
