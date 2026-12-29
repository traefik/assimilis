package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/traefik/assimilis/v2/pkg/generator"
)

type goModule struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

type goModFile struct {
	Module  goModule   `json:"module"`
	Require []goModule `json:"require"`
	Replace []struct {
		Old goModule `json:"old"`
		New goModule `json:"new"`
	} `json:"replace"`
}

func validateDependencyCoverage(ctx context.Context, cfg *generator.Config, validateCfg validateCommandConfig) error {
	if strings.TrimSpace(cfg.RepoName) == "" {
		return fmt.Errorf("--repo-name is required for dependency validation")
	}

	root, err := runGit(ctx, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("failed to locate Git repository: %w", err)
	}

	commit, err := runGit(ctx, root, "rev-parse", "--verify", strings.TrimSpace(validateCfg.releaseRef)+"^{commit}")
	if err != nil {
		return err
	}

	path, err := repositoryRelativePath(root, filepath.Join(cfg.SBOMPath, cfg.RepoName+".cdx.json"))
	if err != nil {
		return fmt.Errorf("invalid SBOM path: %w", err)
	}

	data, err := readReleaseFile(ctx, root, commit, path)
	if err != nil {
		return err
	}

	sbom, err := decodeCoverageSBOM(data)
	if err != nil {
		return err
	}

	if validateCfg.checkGoModules {
		if err := validateGoModuleCoverage(ctx, root, commit, sbom); err != nil {
			return err
		}
	}

	if validateCfg.yarnLock != "" {
		return validateYarnCoverage(ctx, root, commit, validateCfg.yarnLock, sbom)
	}

	return nil
}

func readReleaseFile(ctx context.Context, root, commit, path string) ([]byte, error) {
	data, err := runGit(ctx, root, "cat-file", "blob", commit+":"+path)
	if err != nil {
		return nil, fmt.Errorf("failed to read committed %s at %s: %w", path, commit, err)
	}

	return []byte(data), nil
}

func decodeCoverageSBOM(data []byte) (generator.SBOM, error) {
	if err := validateSBOM(data); err != nil {
		return generator.SBOM{}, fmt.Errorf("invalid SBOM: %w", err)
	}

	var sbom generator.SBOM
	if err := json.Unmarshal(data, &sbom); err != nil {
		return generator.SBOM{}, fmt.Errorf("invalid SBOM: %w", err)
	}

	return sbom, nil
}

func validateGoModuleCoverage(ctx context.Context, root, commit string, sbom generator.SBOM) error {
	data, err := readReleaseFile(ctx, root, commit, "go.mod")
	if err != nil {
		return err
	}

	mod, err := readGoMod(ctx, data)
	if err != nil {
		return err
	}

	required, err := requiredGoModules(mod, func(path string) error {
		return validateLocalGoModule(ctx, root, commit, path)
	})
	if err != nil {
		return err
	}

	available := make(map[string]bool)

	for _, component := range sbom.Components {
		name, version := generator.GoModuleFromPURL(component.PURL)
		if name != "" {
			available[name+"@"+version] = true
		}
	}

	return checkCoverage("Go modules", required, available)
}

func validateLocalGoModule(ctx context.Context, root, commit, path string) error {
	// In-tree modules are part of the release source, with no version to match.
	// Reject external directories, for which the release ref proves nothing.
	if filepath.IsAbs(path) {
		return fmt.Errorf("cannot validate external local Go module %q", path)
	}

	relative, err := repositoryRelativePath(root, filepath.Join(path, "go.mod"))
	if err != nil {
		return fmt.Errorf("cannot validate external local Go module %q: %w", path, err)
	}

	data, err := readReleaseFile(ctx, root, commit, relative)
	if err != nil {
		return fmt.Errorf("local Go module %q is not committed: %w", path, err)
	}

	_, err = readGoMod(ctx, data)

	return err
}

func readGoMod(ctx context.Context, data []byte) (goModFile, error) {
	// Parse the committed go.mod, without resolving or downloading its dependency graph.
	dir, err := os.MkdirTemp("", "assimilis-go-mod-*")
	if err != nil {
		return goModFile{}, err
	}

	defer func() { _ = os.RemoveAll(dir) }()

	path := filepath.Join(dir, "go.mod")
	if err = os.WriteFile(path, data, 0o600); err != nil {
		return goModFile{}, err
	}

	cmd := exec.CommandContext(ctx, "go", "mod", "edit", "-json", path)
	cmd.Dir = filepath.Dir(path)

	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")

	output, err := cmd.Output()
	if err != nil {
		return goModFile{}, fmt.Errorf("failed to read Go modules: %w", err)
	}

	var mod goModFile
	if err := json.Unmarshal(output, &mod); err != nil {
		return goModFile{}, fmt.Errorf("invalid go mod edit output: %w", err)
	}

	if mod.Module.Path == "" {
		return goModFile{}, fmt.Errorf("go.mod has no module declaration")
	}

	return mod, nil
}

func requiredGoModules(mod goModFile, checkLocal func(string) error) ([]string, error) {
	replacements := make(map[goModule]goModule)
	for _, replacement := range mod.Replace {
		replacements[replacement.Old] = replacement.New
	}

	required := make([]string, 0, len(mod.Require))
	for _, module := range mod.Require {
		if replacement, ok := replacements[module]; ok {
			module = replacement
		} else if replacement, ok := replacements[goModule{Path: module.Path}]; ok {
			module = replacement
		}

		if module.Version == "" {
			if err := checkLocal(module.Path); err != nil {
				return nil, err
			}

			continue
		}

		required = append(required, module.Path+"@"+module.Version)
	}

	return required, nil
}

func checkCoverage(kind string, required []string, available map[string]bool) error {
	var missing []string

	for _, key := range required {
		if !available[key] {
			missing = append(missing, key)
		}
	}

	if len(missing) != 0 {
		slices.Sort(missing)

		return fmt.Errorf("SBOM is missing %s or their required versions: %s", kind, strings.Join(slices.Compact(missing), ", "))
	}

	return nil
}
