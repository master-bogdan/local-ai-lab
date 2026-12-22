package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/fileutil"
)

const (
	qdrantCheckpoint = ".local-ai-lab-upgraded-through"
	qdrantReadyURL   = "http://127.0.0.1:6333/readyz"
)

// Qdrant requires the last patch of each intermediate minor release, even
// for a single node. Unmarked collections from Local AI Lab v0.2 use 1.18.
var qdrantIntermediates = []string{"1.19.2", "1.20.4"}

func (p *Plan) requireQdrant(dataDir string) {
	p.QdrantDir = filepath.Join(dataDir, "qdrant")
	p.Steps = append(p.Steps, Step{Kind: WaitHTTP, URL: qdrantReadyURL})
}

func (p Plan) QdrantUpgrades() ([]string, error) {
	if p.QdrantDir == "" {
		return nil, nil
	}
	if !filepath.IsAbs(p.QdrantDir) {
		return nil, errors.New("expected an absolute data directory for Qdrant storage")
	}
	info, err := os.Lstat(p.QdrantDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect Qdrant storage: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected a Qdrant storage directory at %q", p.QdrantDir)
	}
	data, err := os.ReadFile(filepath.Join(p.QdrantDir, qdrantCheckpoint))
	if err == nil {
		version := strings.TrimSpace(string(data))
		index := slices.Index(qdrantIntermediates, version)
		if index < 0 {
			return nil, fmt.Errorf("unknown Qdrant upgrade checkpoint %q", version)
		}
		return slices.Clone(qdrantIntermediates[index+1:]), nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read Qdrant upgrade checkpoint: %w", err)
	}
	entries, err := os.ReadDir(filepath.Join(p.QdrantDir, "collections"))
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("inspect Qdrant collections: %w", err)
	}
	if len(entries) == 0 {
		return nil, nil
	}
	return slices.Clone(qdrantIntermediates), nil
}

func (e CommandExecutor) prepareQdrant(ctx context.Context, plan Plan) error {
	versions, err := plan.QdrantUpgrades()
	if err != nil {
		return err
	}
	checkpoint := filepath.Join(plan.QdrantDir, qdrantCheckpoint)
	if len(versions) == 0 {
		// Mark a new store before its first start so that collections created
		// by the current image are never opened with an older one.
		if err := os.MkdirAll(plan.QdrantDir, 0o700); err != nil {
			return fmt.Errorf("create Qdrant storage: %w", err)
		}
		latest := qdrantIntermediates[len(qdrantIntermediates)-1]
		if err := fileutil.WriteNew(checkpoint, []byte(latest+"\n"), 0o600); err != nil && !os.IsExist(err) {
			return fmt.Errorf("initialize Qdrant upgrade checkpoint: %w", err)
		}
		return nil
	}
	if !e.AllowQdrantUpgrade {
		return errors.New("upgrading existing Qdrant collections requires confirmation")
	}
	if err := e.run(ctx, plan, "docker", "compose", "stop", "open-webui", "qdrant"); err != nil {
		return err
	}
	for _, version := range versions {
		overlay := "deploy/upgrades/qdrant-" + version + ".yaml"
		if err := e.run(ctx, plan, "docker", "compose", "-f", "deploy/compose.yaml", "-f", overlay,
			"up", "-d", "--wait", "qdrant"); err != nil {
			return fmt.Errorf("upgrade Qdrant to %s: %w", version, err)
		}
		readyErr := waitHTTP(ctx, qdrantReadyURL, 5*time.Minute)
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		stopErr := e.run(stopCtx, plan, "docker", "compose", "stop", "qdrant")
		cancel()
		if err := errors.Join(readyErr, stopErr); err != nil {
			return fmt.Errorf("upgrade Qdrant to %s: %w", version, err)
		}
		if err := fileutil.WriteAtomic(checkpoint, []byte(version+"\n"), 0o600); err != nil {
			return fmt.Errorf("record Qdrant upgrade to %s: %w", version, err)
		}
	}
	return nil
}
