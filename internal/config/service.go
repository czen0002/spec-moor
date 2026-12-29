package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/inputs"
	"go.yaml.in/yaml/v3"
)

type ValidationMode string

const (
	Strict   ValidationMode = "strict"
	Warning  ValidationMode = "warning"
	Disabled ValidationMode = "disabled"
)

func (m ValidationMode) Valid() bool {
	return m == Strict || m == Warning || m == Disabled
}

type Service struct {
	Directory  string                       `yaml:"-"`
	Version    int                          `yaml:"version"`
	Name       string                       `yaml:"name"`
	Contract   string                       `yaml:"contract"`
	Server     Server                       `yaml:"server"`
	Validation Validation                   `yaml:"validation"`
	Generation Generation                   `yaml:"generation"`
	History    History                      `yaml:"history"`
	Operations map[string]OperationOverride `yaml:"operations"`
}

type Server struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type Validation struct {
	Mode     ValidationMode `yaml:"mode"`
	Security string         `yaml:"security"`
}

type Generation struct {
	Seed           int64 `yaml:"seed"`
	IgnoreExamples bool  `yaml:"ignoreExamples"`
	MaxRetries     int   `yaml:"maxRetries"`
}

type History struct {
	MaxEntries      int  `yaml:"maxEntries"`
	RedactSensitive bool `yaml:"redactSensitive"`
	CaptureBodies   bool `yaml:"captureBodies"`
}

type OperationOverride struct {
	ValidationMode ValidationMode `yaml:"validationMode"`
}

// LoadService reads service.yaml from the explicit configuration directory or discovers it from startDir.
func LoadService(startDir, explicitDir string) (Service, error) {
	return LoadServiceInputs(startDir, explicitDir, nil)
}

func LoadServiceInputs(startDir, explicitDir string, capture *inputs.Capture) (Service, error) {
	dir, err := serviceDirectory(startDir, explicitDir)
	if err != nil {
		return Service{}, err
	}
	path := filepath.Join(dir, "service.yaml")
	data, err := capture.ReadFile(path)
	return serviceFromFile(dir, data, err)
}

// LoadSelectedService reads a creation command's pinned configuration.
func LoadSelectedService(dir *inputs.ServiceDirectory, capture *inputs.Capture) (Service, error) {
	data, err := dir.ReadConfig()
	if !dir.Current() {
		return Service{}, errors.New("Service directory changed while loading")
	}
	capture.Record(inputs.Path{Name: filepath.Join(dir.Path(), "service.yaml")}, data, err, dir.ReadConfig)
	return serviceFromFile(dir.Path(), data, err)
}

func serviceFromFile(dir string, data []byte, err error) (Service, error) {
	path := filepath.Join(dir, "service.yaml")
	if err != nil {
		return Service{}, fmt.Errorf("load Service configuration %q: %w", path, err)
	}
	service, err := readService(data)
	if err != nil {
		return Service{}, fmt.Errorf("load Service configuration %q: %w", path, err)
	}
	service.Directory = dir
	if !filepath.IsAbs(service.Contract) {
		service.Contract = filepath.Join(dir, service.Contract)
	}
	service.Contract = filepath.Clean(service.Contract)
	return service, nil
}

// DefaultService returns the engine defaults before loading Service configuration.
func DefaultService() Service {
	return Service{
		Server:     Server{Host: "127.0.0.1", Port: 8080},
		Validation: Validation{Mode: Strict, Security: "presence"},
		Generation: Generation{MaxRetries: 3},
		History:    History{MaxEntries: 10000, RedactSensitive: true},
	}
}

func readService(data []byte) (Service, error) {
	service := DefaultService()
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&service); err != nil {
		return Service{}, configurationYAMLError(err, "Service")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return Service{}, configurationYAMLError(err, "Service")
		}
		return Service{}, errors.New("service.yaml must contain one YAML document")
	}

	// yaml.v3 coerces floating-point numbers to Go integers during decoding.
	var integers struct {
		Version strictInteger `yaml:"version"`
		Server  struct {
			Port strictInteger `yaml:"port"`
		} `yaml:"server"`
		Generation struct {
			Seed       strictInteger `yaml:"seed"`
			MaxRetries strictInteger `yaml:"maxRetries"`
		} `yaml:"generation"`
		History struct {
			MaxEntries strictInteger `yaml:"maxEntries"`
		} `yaml:"history"`
	}
	if err := yaml.Unmarshal(data, &integers); err != nil {
		return Service{}, err
	}
	if err := service.validate(); err != nil {
		return Service{}, err
	}
	return service, nil
}

type strictInteger struct{}

func (*strictInteger) UnmarshalYAML(node *yaml.Node) error {
	if node.Tag != "!!int" {
		return fmt.Errorf("line %d: expected an integer", node.Line)
	}
	return nil
}

func (s Service) validate() error {
	if err := ValidateVersion(s.Version); err != nil {
		return err
	}
	if strings.TrimSpace(s.Contract) == "" {
		return errors.New("contract is required")
	}
	if s.Server.Port < 0 || s.Server.Port > 65535 {
		return fmt.Errorf("server.port must be in 0–65535, got %d", s.Server.Port)
	}
	if !s.Validation.Mode.Valid() {
		return fmt.Errorf("invalid validation.mode %q", s.Validation.Mode)
	}
	if s.Validation.Security != "presence" && s.Validation.Security != "off" {
		return fmt.Errorf("invalid validation.security %q", s.Validation.Security)
	}
	if s.Generation.MaxRetries < 0 || s.Generation.MaxRetries > 10 {
		return fmt.Errorf("generation.maxRetries must be in 0–10, got %d", s.Generation.MaxRetries)
	}
	if s.History.MaxEntries < 1 {
		return fmt.Errorf("history.maxEntries must be at least 1, got %d", s.History.MaxEntries)
	}
	for _, key := range slices.Sorted(maps.Keys(s.Operations)) {
		if mode := s.Operations[key].ValidationMode; !mode.Valid() {
			return fmt.Errorf("invalid validationMode %q for Operation override %q", mode, key)
		}
	}
	return nil
}
