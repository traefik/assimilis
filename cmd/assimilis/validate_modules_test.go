package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/traefik/assimilis/v2/pkg/generator"
)

func TestRequiredGoModules(t *testing.T) {
	t.Parallel()

	data := []byte(`module example.org/main

go 1.27.0

require (
	example.org/dep v1.2.3
	example.org/old v1.0.0 // indirect
	example.org/other v1.0.0
)
replace example.org/old => example.org/new v1.1.0
replace example.org/other v1.0.0 => example.org/other v1.2.0
`)

	mod, err := readGoMod(t.Context(), data)
	require.NoError(t, err)

	required, err := requiredGoModules(mod, func(path string) error { return fmt.Errorf("local Go module %s", path) })
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"example.org/dep@v1.2.3", "example.org/new@v1.1.0", "example.org/other@v1.2.0"}, required)

	mod.Replace[0].New = goModule{Path: "../local"}
	_, err = requiredGoModules(mod, func(path string) error { return fmt.Errorf("local Go module %s", path) })
	require.ErrorContains(t, err, "local Go module")
}

func TestDependencyCoverageUsesCommittedFiles(t *testing.T) {
	root := newAmbiguousRefRepo(t)
	t.Chdir(root)

	require.NoError(t, os.MkdirAll(filepath.Join("third_party", "sbom"), 0o755))
	require.NoError(t, os.WriteFile("go.mod", []byte("module example.org/main\n\ngo 1.25.6\nrequire (\nexample.org/mod/v2 v2.0.1\nexample.org/internal v0.0.0\n)\nreplace example.org/internal => ./internal\n"), 0o600))

	require.NoError(t, os.Mkdir("internal", 0o755))
	require.NoError(t, os.WriteFile("internal/go.mod", []byte("module example.org/internal\n\ngo 1.25.6\n"), 0o644))

	sbomPath := filepath.Join("third_party", "sbom", "test.cdx.json")
	validSBOM := `{"bomFormat":"CycloneDX","components":[{"purl":"pkg:golang/example.org/mod@v2.0.1#v2"},{"purl":"pkg:npm/example@1.0.0"}]}`
	require.NoError(t, os.WriteFile(sbomPath, []byte(validSBOM), 0o644))
	require.NoError(t, os.WriteFile("yarn.lock", []byte("# yarn lockfile v1\n\nexample@^1.0.0:\n  version \"1.0.0\"\n"), 0o644))

	gitStderr(t, root, "add", ".")
	gitStderr(t, root, "commit", "-m", "generated")

	cfg := generator.DefaultConfig()
	cfg.RepoName = "test"
	checks := validateCommandConfig{releaseRef: "HEAD", checkGoModules: true, yarnLock: "yarn.lock"}

	require.NoError(t, validateDependencyCoverage(t.Context(), &cfg, checks))
	require.ErrorContains(t, validateLocalGoModule(t.Context(), root, "HEAD", "../external"), "external local Go module")
	require.ErrorContains(t, validateLocalGoModule(t.Context(), root, "HEAD", "./missing"), "not committed")

	// Dependency-only validation does not require a timestamp.
	checks.skipFreshness = true
	require.NoError(t, runValidateCommand(t.Context(), &cfg, checks))

	// A changed working file cannot affect validation of the committed release.
	require.NoError(t, os.WriteFile(sbomPath, []byte(`{"bomFormat":"CycloneDX","components":[]}`), 0o644))
	require.NoError(t, validateDependencyCoverage(t.Context(), &cfg, checks))

	require.NoError(t, os.WriteFile("third_party/.last_generated_at", []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644))
	gitStderr(t, root, "add", sbomPath, "third_party/.last_generated_at")
	gitStderr(t, root, "commit", "-m", "wrong branch output")
	_, err := validateThirdParty(t.Context(), "third_party/.last_generated_at", 12*time.Hour, "HEAD", runGit)
	require.NoError(t, err)
	require.ErrorContains(t, runValidateCommand(t.Context(), &cfg, checks), "example.org/mod/v2@v2.0.1")

	checks.checkGoModules = false
	require.ErrorContains(t, runValidateCommand(t.Context(), &cfg, checks), "example@1.0.0")

	checks.yarnLock = ""
	require.ErrorContains(t, runValidateCommand(t.Context(), &cfg, checks), "--skip-freshness requires")
}
