package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/aquasecurity/trivy/pkg/dependency/parser/nodejs/yarn"
	"github.com/package-url/packageurl-go"
	"github.com/traefik/assimilis/v2/pkg/generator"
)

func validateYarnCoverage(ctx context.Context, root, commit, lockPath string, sbom generator.SBOM) error {
	path, err := repositoryRelativePath(root, lockPath)
	if err != nil {
		return fmt.Errorf("invalid Yarn lockfile path: %w", err)
	}

	data, err := readReleaseFile(ctx, root, commit, path)
	if err != nil {
		return err
	}

	required, err := requiredYarnPackages(ctx, data)
	if err != nil {
		return err
	}

	available := make(map[string]bool)

	for _, component := range sbom.Components {
		purl, err := packageurl.FromString(component.PURL)
		if err == nil && purl.Type == packageurl.TypeNPM {
			name := purl.Name
			if purl.Namespace != "" {
				name = purl.Namespace + "/" + name
			}

			available[name+"@"+purl.Version] = true
		}
	}

	return checkCoverage("Yarn packages", required, available)
}

func requiredYarnPackages(ctx context.Context, data []byte) ([]string, error) {
	packages, _, patterns, err := yarn.NewParser().Parse(ctx, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to parse Yarn lockfile: %w", err)
	}

	if len(packages) == 0 {
		return nil, fmt.Errorf("no npm packages found in Yarn lockfile")
	}

	required := make([]string, 0, len(packages))
	for _, pkg := range packages {
		name := pkg.Name
		// Yarn Classic npm aliases use the actual package identity in the SBOM.
		// Trivy exposes e.g. alias@real-package@^1.0.0 in the descriptor list.
		for _, pattern := range patterns[pkg.ID] {
			target := strings.TrimPrefix(pattern, pkg.Name+"@")
			if i := strings.LastIndex(target, "@"); i > 0 {
				name = target[:i]

				break
			}
		}

		if pkg.Version == "" {
			return nil, fmt.Errorf("no version found for Yarn package %q", name)
		}

		required = append(required, name+"@"+pkg.Version)
	}

	return required, nil
}
