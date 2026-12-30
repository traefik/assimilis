package generator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── Shared helpers ──────────────────────────────────────────────────────────

func TestFirstCopyrightLine(t *testing.T) {
	t.Parallel()

	text := "Mozilla Public License, version 2.0\n\nCopyright (c) 2015 HashiCorp, Inc.\n\nRedistribution..."
	assert.Equal(t, "Copyright (c) 2015 HashiCorp, Inc.", firstCopyrightLine(text))
}

func TestFirstCopyrightLine_CaseInsensitive(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "COPYRIGHT 2009 The Go Authors.", firstCopyrightLine("COPYRIGHT 2009 The Go Authors.\n\nBSD..."))
}

func TestFirstCopyrightLine_NoMatch(t *testing.T) {
	t.Parallel()

	assert.Empty(t, firstCopyrightLine("MIT License\n\nPermission is hereby granted..."))
}

func TestCopyrightTemplatesAndSourceHeaders(t *testing.T) {
	t.Parallel()

	text := "Copyright License. Subject to the terms...\nCopyright [yyyy] [name of copyright owner]\nCopyright {yyyy} {name of copyright owner}\n// Copyright 2024 Example Authors\n"
	assert.Equal(t, "Copyright 2024 Example Authors", firstCopyrightLine(text))

	assert.Empty(t, firstCopyrightLine("copyright doctrines of fair use, fair dealing, or other equivalents."))
	assert.Empty(t, firstCopyrightLine("copyright staring in 2011 when the project was ported over:"))

	dir := t.TempDir()
	moduleDir := filepath.Join(dir, "example.org", "module", "v2@v2.0.0")
	require.NoError(t, os.MkdirAll(moduleDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(moduleDir, "LICENSE"), []byte("Copyright [yyyy] [name of copyright owner]"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(moduleDir, "main.go"), []byte("// Copyright 2024 Example Authors\npackage example\n"), 0o644))
	assert.Equal(t, "Copyright 2024 Example Authors", extractGoCopyrightFromCache(dir, "pkg:golang/example.org/module@v2.0.0#v2"))
	assert.Empty(t, extractGoCopyrightFromCache(dir, "pkg:golang/example.org/module@v2.0.0#../../escape"))
}

func TestGoModuleCorrections(t *testing.T) {
	t.Parallel()

	enricher, err := newCopyrightEnricher(DefaultConfig())
	require.NoError(t, err)
	licenses, err := readJSONData[map[string]string]("", embeddedLicenseCorrectionsPath)
	require.NoError(t, err)

	purl := "pkg:golang/github.com/hashicorp/nomad@v0.0.0-20231213195942-64e3dca9274b#api"
	assert.Equal(t, "MPL-2.0", matchLicenseOverride(purl, licenses))
	assert.Equal(t, "Copyright (c) 2015 HashiCorp, Inc.", enricher.enrich(purl, "Copyright (c) 2020 MariaDB Corporation Ab AND Copyright (c) 2024 IBM Corp."))
	assert.Empty(t, matchLicenseOverride("pkg:golang/github.com/hashicorp/nomad@v1.9.0", licenses))

	assert.Contains(t, enricher.enrich("pkg:golang/github.com/vulcand/oxy@v2.0.3#v2", ""), "Copyright 2017 Mailgun Technologies Inc")
	assert.Equal(t, "Copyright 2019 First Author AND Copyright 2020 Second Author", enricher.enrich("pkg:golang/example.org/module@v1.0.0", "Copyright 2019 First Author AND Copyright 2020 Second Author"))
}

func TestKnownCopyrightPlaceholders(t *testing.T) {
	t.Parallel()

	enricher, err := newCopyrightEnricher(DefaultConfig())
	require.NoError(t, err)
	enricher.gomodcache = t.TempDir()

	assert.Empty(t, enricher.enrich("pkg:golang/github.com/jcmturner/rpc@v2.0.3#v2", "Copyright (c) Acme Corp"))
	assert.Empty(t, enricher.enrich("pkg:npm/caniuse-lite@1.0.30001667", "Copyright (c) 2020-01-01 ACME Corp"))
	assert.Contains(t, enricher.enrich("pkg:npm/doctrine@3.0.0", "Copyright (c) 2023-08-15 ACME Corp"), "JS Foundation")
	assert.Equal(t, "Copyright 2024 Real Author", enricher.enrich("pkg:golang/github.com/jcmturner/rpc@v2.0.3#v2", "Copyright 2024 Real Author"))
	assert.Equal(t, "Copyright (c) ACME Corp", enricher.enrich("pkg:golang/example.org/module@v1.0.0", "Copyright (c) ACME Corp"))
}

// ─── Go ──────────────────────────────────────────────────────────────────────

func TestEscapeModulePath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "github.com/!burnt!sushi/toml", escapeModulePath("github.com/BurntSushi/toml"))
	assert.Equal(t, "golang.org/x/sync", escapeModulePath("golang.org/x/sync"))
	assert.Equal(t, "github.com/hashicorp/go-retryablehttp", escapeModulePath("github.com/hashicorp/go-retryablehttp"))
}

func TestExtractGoCopyrightFromCache(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	modDir := filepath.Join(dir, "golang.org", "x", "sync@v0.19.0")
	require.NoError(t, os.MkdirAll(modDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("Copyright 2009 The Go Authors.\n\nBSD-3-Clause..."), 0o644))

	got := extractGoCopyrightFromCache(dir, "pkg:golang/golang.org/x/sync@v0.19.0?goarch=arm64&goos=darwin&type=module")
	assert.Equal(t, "Copyright 2009 The Go Authors.", got)
}

func TestAdditionalGoNotices(t *testing.T) {
	t.Parallel()

	for name, notice := range map[string]string{
		"NOTICE.txt":  "Copyright 2017-2020 Elasticsearch B.V.",
		"LICENSE.MIT": "Copyright (c) 2015 Conrad Irwin",
		"COPYRIGHT":   "©2018-2019 Liquid Web, LLC",
	} {
		dir := t.TempDir()
		module := filepath.Join(dir, "example.org", "dep@v1.0.0")
		require.NoError(t, os.MkdirAll(module, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(module, name), []byte(notice), 0o644))
		assert.Equal(t, notice, extractGoCopyrightFromCache(dir, "pkg:golang/example.org/dep@v1.0.0"))
	}
}

func TestExtractGoCopyrightFromCache_EscapedPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	modDir := filepath.Join(dir, "github.com", "!burnt!sushi", "toml@v1.3.2")
	require.NoError(t, os.MkdirAll(modDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("The MIT License (MIT)\n\nCopyright (c) 2013 TOML Authors"), 0o644))

	got := extractGoCopyrightFromCache(dir, "pkg:golang/github.com/BurntSushi/toml@v1.3.2")
	assert.Equal(t, "Copyright (c) 2013 TOML Authors", got)
}

func TestExtractGoCopyrightFromCache_EscapedVersion(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	modDir := filepath.Join(dir, "github.com", "foo", "bar@v1.0.0-!r!c1")
	require.NoError(t, os.MkdirAll(modDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("Copyright (c) 2024 Foo"), 0o644))

	got := extractGoCopyrightFromCache(dir, "pkg:golang/github.com/foo/bar@v1.0.0-RC1")
	assert.Equal(t, "Copyright (c) 2024 Foo", got)
}

func TestExtractGoCopyrightFromCache_PercentEncodedVersion(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	modDir := filepath.Join(dir, "github.com", "!azure", "azure-sdk-for-go@v68.0.0+incompatible")
	require.NoError(t, os.MkdirAll(modDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("Copyright 2014-2017 Microsoft"), 0o644))

	// syft percent-encodes "+" per the PURL spec.
	got := extractGoCopyrightFromCache(dir, "pkg:golang/github.com/Azure/azure-sdk-for-go@v68.0.0%2Bincompatible?type=module")
	assert.Equal(t, "Copyright 2014-2017 Microsoft", got)
}

func TestExtractGoCopyrightFromCache_RejectsPathEscape(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")

	// Reachable only by escaping the cache directory, either directly or through
	// the version, and reachable only if the escape is decoded but unchecked.
	for _, outside := range []string{filepath.Join(dir, "outside@v1"), filepath.Join(cache, "outside")} {
		require.NoError(t, os.MkdirAll(outside, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(outside, "LICENSE"), []byte("Copyright (c) Someone Else"), 0o644))
	}

	for _, purl := range []string{
		"pkg:golang/../outside@v1",
		"pkg:golang/%2E%2E/outside@v1",
		"pkg:golang/mod@../outside",
		"pkg:golang//absolute@v1",
	} {
		assert.Empty(t, extractGoCopyrightFromCache(cache, purl), purl)
	}
}

func TestExtractGoCopyrightFromCache_NotFound(t *testing.T) {
	t.Parallel()

	assert.Empty(t, extractGoCopyrightFromCache("/nonexistent/path", "pkg:golang/golang.org/x/sync@v0.19.0"))
}

// ─── npm ─────────────────────────────────────────────────────────────────────

func TestParseNpmPURL(t *testing.T) {
	t.Parallel()

	name, ver := parseNpmPURL("pkg:npm/lodash@4.17.21")
	assert.Equal(t, "lodash", name)
	assert.Equal(t, "4.17.21", ver)

	// Scoped package, non-encoded
	name, ver = parseNpmPURL("pkg:npm/@babel/core@7.25.7")
	assert.Equal(t, "@babel/core", name)
	assert.Equal(t, "7.25.7", ver)

	// Scoped package, URL-encoded
	name, ver = parseNpmPURL("pkg:npm/%40babel%2Fcore@7.25.7")
	assert.Equal(t, "@babel/core", name)
	assert.Equal(t, "7.25.7", ver)
}

func TestExtractNpmCopyright_LicenseFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "lodash")
	require.NoError(t, os.MkdirAll(pkgDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "LICENSE"), []byte("MIT License\n\nCopyright (c) 2012-2018 The Dojo Foundation <http://dojofoundation.org/>"), 0o644))

	got := extractNpmCopyright(dir, "pkg:npm/lodash@4.17.21")
	assert.Equal(t, "Copyright (c) 2012-2018 The Dojo Foundation <http://dojofoundation.org/>", got)
}

func TestExtractNpmCopyright_PackageJSONAuthorString(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "some-pkg")
	require.NoError(t, os.MkdirAll(pkgDir, 0o755))

	pkg := map[string]any{"author": "Jane Doe <jane@example.com> (https://jane.dev)"}

	data, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("Failed to marshal package.json: %v", err)
	}

	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "package.json"), data, 0o644))

	got := extractNpmCopyright(dir, "pkg:npm/some-pkg@1.0.0")
	assert.Equal(t, "Copyright (c) Jane Doe", got)
}

func TestExtractNpmCopyright_PackageJSONAuthorObject(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "some-pkg")
	require.NoError(t, os.MkdirAll(pkgDir, 0o755))

	pkg := map[string]any{"author": map[string]any{"name": "Acme Corp", "email": "hi@acme.com"}}

	data, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("Failed to marshal package.json: %v", err)
	}

	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "package.json"), data, 0o644))

	got := extractNpmCopyright(dir, "pkg:npm/some-pkg@1.0.0")
	assert.Equal(t, "Copyright (c) Acme Corp", got)
}

func TestExtractNpmCopyright_ScopedPackage(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "@babel", "core")
	require.NoError(t, os.MkdirAll(pkgDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "LICENSE"), []byte("MIT\n\nCopyright (c) 2014-present Sebastian McKenzie"), 0o644))

	got := extractNpmCopyright(dir, "pkg:npm/@babel/core@7.25.7")
	assert.Equal(t, "Copyright (c) 2014-present Sebastian McKenzie", got)
}

func TestExtractNpmCopyright_EmptyDir(t *testing.T) {
	t.Parallel()

	assert.Empty(t, extractNpmCopyright("", "pkg:npm/lodash@4.17.21"))
}

// ─── Python ──────────────────────────────────────────────────────────────────

func TestExtractPythonCopyright(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	distInfo := filepath.Join(dir, "requests-2.28.0.dist-info")
	require.NoError(t, os.MkdirAll(distInfo, 0o755))

	metadata := "Metadata-Version: 2.1\nName: requests\nVersion: 2.28.0\nAuthor: Kenneth Reitz\nAuthor-email: me@kennethreitz.org\n"
	require.NoError(t, os.WriteFile(filepath.Join(distInfo, "METADATA"), []byte(metadata), 0o644))

	got := extractPythonCopyright(dir, "pkg:pypi/requests@2.28.0")
	assert.Equal(t, "Copyright (c) Kenneth Reitz", got)
}

func TestExtractPythonCopyright_HyphenToUnderscore(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Packaging tool stored it with underscores
	distInfo := filepath.Join(dir, "black_formatter-24.1.0.dist-info")
	require.NoError(t, os.MkdirAll(distInfo, 0o755))

	metadata := "Metadata-Version: 2.1\nName: black-formatter\nVersion: 24.1.0\nAuthor: Łukasz Langa\n"
	require.NoError(t, os.WriteFile(filepath.Join(distInfo, "METADATA"), []byte(metadata), 0o644))

	got := extractPythonCopyright(dir, "pkg:pypi/black-formatter@24.1.0")
	assert.Equal(t, "Copyright (c) Łukasz Langa", got)
}

func TestExtractPythonCopyright_UnknownAuthor(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	distInfo := filepath.Join(dir, "pkg-1.0.0.dist-info")
	require.NoError(t, os.MkdirAll(distInfo, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(distInfo, "METADATA"), []byte("Author: UNKNOWN\n"), 0o644))

	assert.Empty(t, extractPythonCopyright(dir, "pkg:pypi/pkg@1.0.0"))
}

func TestExtractPythonCopyright_EmptyDir(t *testing.T) {
	t.Parallel()

	assert.Empty(t, extractPythonCopyright("", "pkg:pypi/requests@2.28.0"))
}
