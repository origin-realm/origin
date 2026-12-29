package catchment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

const (
	experimentConfigName           = "experiment.json"
	PolicyBaseline                 = rules.PolicyBaseline
	PolicyAdaptive                 = rules.PolicyAdaptive
	ExperimentDriverImplementation = rules.ExperimentDriverImplementation
	SubjectForcingMask             = rules.SubjectForcingMask
	ForcingMaskPath                = rules.ForcingMaskPath
	ExperimentAionID               = rules.ExperimentAionID
	ExperimentRunID                = rules.ExperimentRunID
)

type ExperimentPolicy = rules.ExperimentPolicy
type ExperimentConfig = rules.ExperimentConfig

func NewExperimentConfig(profile string, policy ExperimentPolicy) (ExperimentConfig, error) {
	return rules.NewExperimentConfig(profile, policy)
}

func ExperimentRealm(config ExperimentConfig) (spec.Realm, error) {
	return rules.ExperimentRealm(config)
}

func ExperimentBindings() kernel.RuntimeBindings { return rules.ExperimentBindings() }

func ExperimentHostRegistry() (genesis.HostRegistry, error) { return rules.ExperimentHostRegistry() }

func writeExperimentConfig(root string, config ExperimentConfig) error {
	if err := rules.ValidateExperimentConfig(config); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, experimentConfigName), append(raw, '\n'), 0o600)
}

func loadExperimentConfig(root string) (ExperimentConfig, error) {
	path := filepath.Join(root, experimentConfigName)
	info, err := os.Lstat(path)
	if err != nil {
		return ExperimentConfig{}, fmt.Errorf("catchment: experiment config: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ExperimentConfig{}, errors.New("catchment: experiment config is an unsafe path alias")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ExperimentConfig{}, err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return ExperimentConfig{}, errors.New("catchment: experiment config is empty or torn")
	}
	var config ExperimentConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return ExperimentConfig{}, fmt.Errorf("catchment: experiment config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return ExperimentConfig{}, errors.New("catchment: experiment config has multiple values")
	} else if !errors.Is(err, io.EOF) {
		return ExperimentConfig{}, fmt.Errorf("catchment: experiment config trailing data: %w", err)
	}
	if err := rules.ValidateExperimentConfig(config); err != nil {
		return ExperimentConfig{}, err
	}
	return config, nil
}
