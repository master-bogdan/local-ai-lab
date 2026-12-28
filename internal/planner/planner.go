package planner

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"unicode"
)

const contextTokenBoundary = 65536

// Input contains discovery facts for an existing local Ollama and Codex session.
type Input struct {
	Endpoint, CodexPath, LabRoot, Model string
	Running, Compatible, Local, Tools   bool
	ContextTokens                       int
}

// Plan is the only settings destination created by a successful Codex preview.
type Plan struct {
	Endpoint, CodexPath, Model, CodexHome string
	ReuseOllama, ReuseCodex, WarnContext  bool
}

// PlanCodex validates discovery facts and plans reuse without touching the host.
func PlanCodex(in Input) (Plan, error) {
	if err := validateEndpoint(in.Endpoint); err != nil {
		return Plan{}, err
	}
	if err := validatePrivatePath("Codex path", in.CodexPath); err != nil {
		return Plan{}, err
	}
	if err := validatePrivatePath("Lab root", in.LabRoot); err != nil {
		return Plan{}, err
	}
	if err := validateModel(in.Model); err != nil {
		return Plan{}, err
	}
	if !in.Running {
		return Plan{}, errors.New("ollama is not running")
	}
	if !in.Compatible {
		return Plan{}, errors.New("codex is not compatible")
	}
	if !in.Local {
		return Plan{}, errors.New("the selected model is not local")
	}
	if !in.Tools {
		return Plan{}, errors.New("the selected model does not support tools")
	}
	if in.ContextTokens < 0 {
		return Plan{}, errors.New("context tokens cannot be negative")
	}

	return Plan{
		Endpoint:    in.Endpoint,
		CodexPath:   in.CodexPath,
		Model:       in.Model,
		CodexHome:   in.LabRoot + "/agents/codex",
		ReuseOllama: true,
		ReuseCodex:  true,
		WarnContext: in.ContextTokens < contextTokenBoundary,
	}, nil
}

func validateEndpoint(endpoint string) error {
	if containsForbiddenControl(endpoint) {
		return errors.New("endpoint contains a control character")
	}

	host := endpoint
	portText := ""
	var foundPort bool
	if strings.HasPrefix(endpoint, "[") {
		closing := strings.Index(endpoint, "]")
		if closing < 0 {
			return errors.New("IPv6 endpoint must use one bracketed address")
		}
		remainder := endpoint[closing+1:]
		if !strings.HasPrefix(remainder, ":") {
			return errors.New("IPv6 endpoint must include an explicit port")
		}
		host = endpoint[1:closing]
		portText = remainder[1:]
		foundPort = true
	} else if strings.Count(endpoint, ":") == 1 {
		var found bool
		host, portText, found = strings.Cut(endpoint, ":")
		if !found {
			return errors.New("endpoint must include an explicit decimal port")
		}
		foundPort = true
	}
	if !foundPort {
		return errors.New("endpoint must include an explicit decimal port")
	}

	address, err := netip.ParseAddr(host)
	if err != nil || address.Zone() != "" {
		return errors.New("endpoint must be a numeric loopback address")
	}
	if strings.HasPrefix(endpoint, "[") {
		if !address.Is6() || strings.Contains(host, ".") {
			return errors.New("endpoint must be a numeric loopback address")
		}
	} else if !address.Is4() {
		return errors.New("endpoint must be a numeric IPv4 loopback address")
	}
	if !address.IsLoopback() {
		return errors.New("endpoint must use a loopback address")
	}
	return validatePort(portText)
}

func validatePort(portText string) error {
	if portText == "" || len(portText) > 5 {
		return errors.New("endpoint port must be between 1 and 65535")
	}
	for _, character := range portText {
		if character < '0' || character > '9' {
			return errors.New("endpoint port must be an explicit decimal number")
		}
	}
	if len(portText) > 1 && portText[0] == '0' {
		return errors.New("endpoint port must not contain leading zeros")
	}
	port := 0
	for _, character := range portText {
		port = port*10 + int(character-'0')
	}
	if port < 1 || port > 65535 {
		return errors.New("endpoint port must be between 1 and 65535")
	}
	return nil
}

func validatePrivatePath(label, value string) error {
	if containsForbiddenControl(value) {
		return fmt.Errorf("%s contains a control character", label)
	}
	if !strings.HasPrefix(value, "/") {
		return fmt.Errorf("%s must be an absolute POSIX path", label)
	}
	if value == "/" {
		return fmt.Errorf("%s cannot be the filesystem root", label)
	}
	for _, segment := range strings.Split(value[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("%s must be a clean path without empty or dot segments", label)
		}
	}
	return nil
}

func validateModel(model string) error {
	if model == "" {
		return errors.New("model is required")
	}
	for _, character := range model {
		if unicode.IsSpace(character) || unicode.IsControl(character) {
			return errors.New("model cannot contain whitespace or control characters")
		}
	}
	lowerModel := strings.ToLower(model)
	if strings.HasSuffix(lowerModel, "-cloud") || strings.HasSuffix(lowerModel, ":cloud") {
		return errors.New("cloud models cannot be planned as local models")
	}
	return nil
}

func containsForbiddenControl(value string) bool {
	for _, character := range value {
		if character == 0 || character == '\r' || character == '\n' {
			return true
		}
	}
	return false
}
