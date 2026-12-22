package runtime

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/config"
	"github.com/master-bogdan/local-ai-lab/internal/download"
	"github.com/master-bogdan/local-ai-lab/internal/fileutil"
	"github.com/master-bogdan/local-ai-lab/internal/models"
)

type StepKind string

const (
	PullImages  StepKind = "pull-images"
	StartOllama StepKind = "start-ollama"
	PullModel   StepKind = "pull-model"
	StopAll     StepKind = "stop-all"
	WaitHTTP    StepKind = "wait-http"
)

type Step struct {
	Kind     StepKind
	Command  string
	Args     []string
	Model    string
	URL      string
	Root     string
	Platform string
	Artifact *models.Artifact
}

type Plan struct {
	Steps        []Step
	LoopbackOnly bool
	Workload     Workload
	Environment  []string
	QdrantDir    string
	finalRunning bool
}

type Workload string

const comfyDesktopApp = "Comfy Desktop"

const (
	Coding         Workload = "coding"
	Images         Workload = "images"
	Infrastructure Workload = "infrastructure"
	Both           Workload = "both"
)

func InstallPlan(installation config.Installation) Plan {
	services := selectedServices(installation, Coding)
	steps := make([]Step, 0, len(installation.Models)+4)
	if len(services) > 0 {
		steps = append(steps, Step{Kind: PullImages, Command: "docker", Args: append([]string{"compose", "pull"}, services...)})
	}
	if installation.Platform == "darwin" {
		steps = append(steps,
			Step{Command: "open", Args: []string{"-a", "Ollama"}},
			Step{Kind: WaitHTTP, URL: "http://127.0.0.1:11434/api/version"},
		)
	} else {
		steps = append(steps, Step{Kind: StartOllama, Command: "docker", Args: []string{"compose", "up", "-d", "--wait", "ollama"}})
	}
	for _, model := range installation.Models {
		steps = append(steps, modelPullStep(installation, model))
	}
	if installation.Platform == "darwin" {
		steps = append(steps, Step{Kind: StopAll, Command: "osascript", Args: []string{"-e", `quit app "Ollama"`}})
	} else {
		steps = append(steps, Step{Kind: StopAll, Command: "docker", Args: []string{"compose", "down", "--remove-orphans"}})
	}
	return Plan{Steps: steps, LoopbackOnly: true, Environment: composeEnvironment(installation)}
}

func (p Plan) LeavesServicesRunning() bool {
	return p.finalRunning
}

func (p Plan) PullsModel(name string) bool {
	for _, step := range p.Steps {
		if step.Kind == PullModel && step.Model == name {
			return true
		}
	}
	return false
}

func StartPlan(installation config.Installation, workload Workload) Plan {
	services := selectedServices(installation, workload)
	steps := make([]Step, 0, 3)
	if len(services) > 0 {
		steps = append(steps, Step{Command: "docker", Args: append([]string{"compose", "up", "-d", "--wait"}, services...)})
	}
	if installation.Platform == "darwin" && (workload == Coding || workload == Both) {
		steps = append([]Step{{Command: "open", Args: []string{"-a", "Ollama"}}}, steps...)
	}
	if installation.Platform == "darwin" && (workload == Images || workload == Both) {
		steps = append(steps, Step{Command: "open", Args: []string{"-a", comfyDesktopApp}})
	}
	plan := Plan{
		Steps: steps, LoopbackOnly: true, Workload: workload,
		Environment: composeEnvironment(installation), finalRunning: true,
	}
	if installation.Services.Knowledge {
		plan.requireQdrant(installation.DataDir)
	}
	return plan
}

func selectedServices(installation config.Installation, workload Workload) []string {
	services := make([]string, 0, 4)
	if workload == Coding || workload == Both {
		if installation.Platform != "darwin" {
			services = append(services, "ollama")
		}
	}
	if installation.Services.Search {
		services = append(services, "searxng")
	}
	if installation.Services.Knowledge {
		services = append(services, "qdrant")
	}
	if installation.Services.WebUI && (workload == Coding || workload == Both) {
		services = append(services, "open-webui")
	}
	if installation.Services.Monitoring {
		services = append(services, "cadvisor", "prometheus", "grafana")
	}
	if installation.Modules.ComfyUI && installation.Platform != "darwin" && (workload == Images || workload == Both) {
		services = append(services, "comfyui")
	}
	return services
}

func StopPlan(installation config.Installation) Plan {
	steps := []Step{{Command: "docker", Args: []string{"compose", "down", "--remove-orphans"}}}
	if installation.Platform == "darwin" {
		steps = append(steps, Step{Command: "osascript", Args: []string{"-e", `quit app "Ollama"`}})
		if installation.Modules.ComfyUI {
			steps = append(steps, Step{Command: "osascript", Args: []string{"-e", `quit app "Comfy Desktop"`}})
		}
	}
	return Plan{Steps: steps, LoopbackOnly: true, Environment: composeEnvironment(installation)}
}

func SwitchPlan(installation config.Installation, previous, next Workload) Plan {
	plan := StartPlan(installation, next)
	if previous == next || previous == "" {
		return plan
	}
	stops := make([]Step, 0, 2)
	if usesCoding(previous) && !usesCoding(next) {
		stops = append(stops, stopEngine(installation.Platform, "Ollama", "ollama"))
	}
	if installation.Modules.ComfyUI && usesImages(previous) && !usesImages(next) {
		stops = append(stops, stopEngine(installation.Platform, comfyDesktopApp, "comfyui"))
	}
	plan.Steps = append(stops, plan.Steps...)
	return plan
}

func usesCoding(workload Workload) bool {
	return workload == Coding || workload == Both
}

func usesImages(workload Workload) bool {
	return workload == Images || workload == Both
}

func stopEngine(platform, appName, service string) Step {
	if platform == "darwin" {
		return Step{Command: "osascript", Args: []string{"-e", fmt.Sprintf(`quit app %q`, appName)}}
	}
	return Step{Command: "docker", Args: []string{"compose", "stop", service}}
}

func StatusPlan(installation config.Installation) Plan {
	return Plan{
		Steps:        []Step{{Command: "docker", Args: []string{"compose", "ps"}}},
		LoopbackOnly: true, Environment: composeEnvironment(installation),
	}
}

func LogsPlan(installation config.Installation) Plan {
	return Plan{
		Steps:        []Step{{Command: "docker", Args: []string{"compose", "logs", "-f", "--tail", "100"}}},
		LoopbackOnly: true, Environment: composeEnvironment(installation),
	}
}

func OllamaStartPlan(installation config.Installation) Plan {
	steps := []Step{{Command: "docker", Args: []string{"compose", "up", "-d", "--wait", "ollama"}}}
	if installation.Platform == "darwin" {
		steps = []Step{
			{Command: "open", Args: []string{"-a", "Ollama"}},
			{Kind: WaitHTTP, URL: "http://127.0.0.1:11434/api/version"},
		}
	}
	return Plan{
		Steps: steps, LoopbackOnly: true, Environment: composeEnvironment(installation), finalRunning: true,
	}
}

func KnowledgeStartPlan(installation config.Installation) Plan {
	services := []string{"ollama", "qdrant"}
	steps := []Step{{Command: "docker", Args: append([]string{"compose", "up", "-d", "--wait"}, services...)}}
	if installation.Platform == "darwin" {
		steps = []Step{
			{Command: "open", Args: []string{"-a", "Ollama"}},
			{Kind: WaitHTTP, URL: "http://127.0.0.1:11434/api/version"},
			{Command: "docker", Args: []string{"compose", "up", "-d", "--wait", "qdrant"}},
		}
	}
	plan := Plan{
		Steps: steps, LoopbackOnly: true, Environment: composeEnvironment(installation), finalRunning: true,
	}
	plan.requireQdrant(installation.DataDir)
	return plan
}

func ModelListPlan(installation config.Installation) Plan {
	return Plan{
		Steps:        []Step{ollamaStep(installation.Platform, "list")},
		LoopbackOnly: true, Environment: composeEnvironment(installation),
	}
}

func ModelPullPlan(installation config.Installation, model string) Plan {
	return Plan{
		Steps:        []Step{modelPullStep(installation, model)},
		LoopbackOnly: true, Environment: composeEnvironment(installation),
	}
}

func ModelRemovePlan(installation config.Installation, model string) Plan {
	return Plan{
		Steps:        []Step{ollamaStep(installation.Platform, "rm", model)},
		LoopbackOnly: true, Environment: composeEnvironment(installation),
	}
}

func ComfyInstallPlan(installation config.Installation) Plan {
	if installation.Platform == "darwin" {
		return Plan{Steps: []Step{{Command: "brew", Args: []string{"install", "--cask", "comfy"}}}, LoopbackOnly: true}
	}
	return Plan{
		Steps:        []Step{{Command: "docker", Args: []string{"compose", "build", "comfyui"}}},
		LoopbackOnly: true, Environment: composeEnvironment(installation),
	}
}

func MonitoringInstallPlan(installation config.Installation) Plan {
	return Plan{
		Steps: []Step{{
			Kind: PullImages, Command: "docker",
			Args: []string{"compose", "pull", "cadvisor", "prometheus", "grafana"},
		}},
		LoopbackOnly: true,
		Environment:  composeEnvironment(installation),
	}
}

func ComfyStartPlan(installation config.Installation) Plan {
	if installation.Platform == "darwin" {
		return Plan{Steps: []Step{{Command: "open", Args: []string{"-a", comfyDesktopApp}}}, LoopbackOnly: true}
	}
	return Plan{
		Steps:        []Step{{Command: "docker", Args: []string{"compose", "up", "-d", "--wait", "comfyui"}}},
		LoopbackOnly: true, Environment: composeEnvironment(installation), finalRunning: true,
	}
}

func ComfyStopPlan(installation config.Installation) Plan {
	var step Step
	if installation.Platform == "darwin" {
		step = Step{Command: "osascript", Args: []string{"-e", `quit app "Comfy Desktop"`}}
	} else {
		step = Step{Command: "docker", Args: []string{"compose", "stop", "comfyui"}}
	}
	return Plan{Steps: []Step{step}, LoopbackOnly: true, Environment: composeEnvironment(installation)}
}

func ollamaStep(platform string, args ...string) Step {
	if platform == "darwin" {
		return Step{Command: "ollama", Args: args}
	}
	composeArgs := []string{"compose", "exec", "-T", "ollama", "ollama"}
	return Step{Command: "docker", Args: append(composeArgs, args...)}
}

func composeEnvironment(installation config.Installation) []string {
	files := []string{"deploy/compose.yaml"}
	switch {
	case installation.Platform == "darwin":
		files = append(files, "deploy/compose.macos.yaml")
	case installation.Runtime == "rocm":
		files = append(files, "deploy/compose.rocm.yaml")
	case installation.Runtime == "vulkan" || installation.Runtime == "xpu":
		files = append(files, "deploy/compose.vulkan.yaml")
	default:
		files = append(files, "deploy/compose.nvidia.yaml")
	}
	contextLength := installation.ContextLength
	if contextLength == 0 {
		contextLength = 32768
		if installation.Runtime == "vulkan" || installation.Runtime == "xpu" {
			contextLength = 16384
		}
	}
	embeddingModel := installation.EmbeddingModel
	if embeddingModel == "" {
		embeddingModel = "qwen3-embedding:0.6b"
	}
	return []string{
		"LOCAL_AI_DATA_DIR=" + installation.DataDir,
		fmt.Sprintf("LOCAL_AI_UID=%d", os.Getuid()),
		fmt.Sprintf("LOCAL_AI_GID=%d", os.Getgid()),
		"COMPOSE_FILE=" + strings.Join(files, string(os.PathListSeparator)),
		"SEARXNG_SECRET=" + installation.Secrets.SearXNG,
		"GRAFANA_PASSWORD=" + installation.Secrets.Grafana,
		fmt.Sprintf("OLLAMA_CONTEXT_LENGTH=%d", contextLength),
		"EMBEDDING_MODEL=" + embeddingModel,
	}
}

type CommandExecutor struct {
	Dir                string
	Stdout             io.Writer
	Stderr             io.Writer
	AllowQdrantUpgrade bool
}

func (e CommandExecutor) Execute(ctx context.Context, plan Plan) error {
	if plan.QdrantDir != "" {
		if err := e.prepareQdrant(ctx, plan); err != nil {
			return err
		}
	}
	for _, step := range plan.Steps {
		if step.Kind == WaitHTTP {
			if err := waitHTTP(ctx, step.URL, 90*time.Second); err != nil {
				return err
			}
			continue
		}
		if step.Artifact != nil {
			if err := e.installArtifactModel(ctx, plan, step); err != nil {
				return err
			}
			continue
		}
		if err := e.run(ctx, plan, step.Command, step.Args...); err != nil {
			return err
		}
	}
	return nil
}

func (e CommandExecutor) run(ctx context.Context, plan Plan, name string, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	command.Dir = e.Dir
	command.Env = append(os.Environ(), plan.Environment...)
	command.Stdout = e.Stdout
	command.Stderr = e.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("run %s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func (e CommandExecutor) installArtifactModel(ctx context.Context, plan Plan, step Step) error {
	artifact := step.Artifact
	asset := download.Asset{
		Name: artifact.Filename, URL: artifact.URL, Path: artifact.Path,
		SHA256: artifact.SHA256, SizeBytes: artifact.SizeBytes,
	}
	lastPercent := -1
	progress := func(name string, downloaded, total uint64) {
		if e.Stdout == nil || total == 0 {
			return
		}
		percent := int(downloaded * 100 / total)
		if percent == lastPercent {
			return
		}
		lastPercent = percent
		fmt.Fprintf(e.Stdout, "\rDownloading %s %3d%%", name, percent)
	}
	if err := download.New(&http.Client{}).Install(ctx, []download.Asset{asset}, step.Root, progress); err != nil {
		return fmt.Errorf("prepare %s: %w", step.Model, err)
	}
	if e.Stdout != nil && lastPercent >= 0 {
		fmt.Fprintln(e.Stdout)
	}
	command, args, modelfile, err := artifactImportCommand(step)
	if err != nil {
		return err
	}
	if err := fileutil.WriteAtomic(modelfile, []byte("FROM ./"+artifact.Filename+"\n"), 0o600); err != nil {
		return fmt.Errorf("write %s Modelfile: %w", step.Model, err)
	}
	process := exec.CommandContext(ctx, command, args...)
	process.Dir = e.Dir
	process.Env = append(os.Environ(), plan.Environment...)
	process.Stdout = e.Stdout
	process.Stderr = e.Stderr
	if err := process.Run(); err != nil {
		return fmt.Errorf("import %s: %w", step.Model, err)
	}
	return nil
}

func artifactImportCommand(step Step) (string, []string, string, error) {
	hostArtifact := filepath.Join(step.Root, filepath.FromSlash(step.Artifact.Path))
	modelfile := filepath.Join(filepath.Dir(hostArtifact), "Modelfile")
	if step.Platform == "darwin" {
		return "ollama", []string{"create", step.Model, "-f", modelfile}, modelfile, nil
	}
	ollamaRoot := filepath.Join(step.Root, "models", "ollama")
	relative, err := filepath.Rel(ollamaRoot, modelfile)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", nil, "", fmt.Errorf("model artifact is outside Ollama data root")
	}
	containerPath := "/root/.ollama/" + filepath.ToSlash(relative)
	args := []string{"compose", "exec", "-T", "ollama", "ollama", "create", step.Model, "-f", containerPath}
	return "docker", args, modelfile, nil
}

func waitHTTP(ctx context.Context, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("%s did not become ready within %s", url, timeout)
}

func modelPullStep(installation config.Installation, model string) Step {
	if catalogModel, ok := models.Lookup(model); ok && catalogModel.Artifact != nil {
		return Step{
			Kind: PullModel, Model: model, Root: installation.DataDir,
			Platform: installation.Platform, Artifact: catalogModel.Artifact,
		}
	}
	if installation.Platform == "darwin" {
		return Step{Kind: PullModel, Command: "ollama", Args: []string{"pull", model}, Model: model}
	}
	return Step{
		Kind:    PullModel,
		Command: "docker",
		Args:    []string{"compose", "exec", "-T", "ollama", "ollama", "pull", model},
		Model:   model,
	}
}
