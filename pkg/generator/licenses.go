package generator

import (
	"slices"
	"strings"

	"github.com/aquasecurity/trivy/pkg/licensing/expression"
)

func normalizeLicenseIDs(licenses []LicenseChoice, licenseMap map[string]string) []string {
	var ids []string

	for _, item := range licenses {
		if item.License != nil && item.License.ID != "" {
			id := item.License.ID

			// If we have a mapping for this ID (e.g. LicenseRef-MIT-X11 -> MIT), use the mapped value.
			if mapped, ok := licenseMap[id]; ok && mapped != "" {
				id = mapped
			}

			ids = append(ids, id)

			continue
		}

		ids = append(ids, resolveExpression(item, licenseMap)...)
	}

	return uniqSorted(ids)
}

func resolveExpression(item LicenseChoice, licenseMap map[string]string) []string {
	expr := strings.TrimSpace(firstNonEmpty(item.Expression, func() string {
		if item.License != nil {
			return item.License.Name
		}

		return ""
	}))
	if expr == "" {
		return nil
	}

	// cyclonedx-py emits PyPI Trove classifiers (e.g. "License :: OSI Approved ::
	// Apache Software License") verbatim. Strip the classifier prefix so the
	// remaining human name can be resolved through licenseMap or SPDX instead of
	// degenerating into an opaque LicenseRef-License-OSI-Approved-* identifier.
	expr = stripTrovePrefix(expr)
	if expr == "" {
		return nil
	}

	if mapped, ok := licenseMap[expr]; ok && mapped != "" {
		return []string{mapped}
	}

	// Parse the full expression (handles parentheses and AND/OR/WITH) and let
	// NormalizeForSPDX replace spaces / invalid runes inside each SimpleExpr so
	// that names like "Apache 2.0" become "Apache-2.0" before the SPDX lookup.
	parsed, err := expression.Normalize(expr, expression.NormalizeForSPDX)
	if err != nil {
		return []string{resolveSingleLicense(expr, licenseMap)}
	}

	var ids []string
	for _, lic := range collectSimpleLicenses(parsed) {
		ids = append(ids, resolveSingleLicense(lic, licenseMap))
	}

	return ids
}

// collectSimpleLicenses walks the parsed license expression and returns the
// SPDX-like string of every leaf SimpleExpr, in left-to-right order.
func collectSimpleLicenses(e expression.Expression) []string {
	switch v := e.(type) {
	case expression.SimpleExpr:
		return []string{v.String()}
	case expression.CompoundExpr:
		return append(collectSimpleLicenses(v.Left()), collectSimpleLicenses(v.Right())...)
	}

	return nil
}

// resolveSingleLicense turns one already-cleaned token into its final ID:
// licenseMap override, canonical SPDX ID, or a LicenseRef- fallback (which can
// itself be remapped by licenseMap).
func resolveSingleLicense(lic string, licenseMap map[string]string) string {
	if mapped := mappedLicenseID(lic, licenseMap); mapped != "" {
		return mapped
	}

	if spdxID, ok := expression.SPDXLicenseID(lic); ok {
		return spdxID
	}

	// SPDX exceptions are absent from the license list but their text sits next to
	// the license texts, so keep the ID rather than degrading it to a LicenseRef-*
	// that has no retrievable text.
	if exc, ok := canonicalSPDXException(lic); ok {
		return exc
	}

	// Pass-through any LicenseRef-* the SBOM already provided.
	if strings.HasPrefix(lic, "LicenseRef-") {
		if mapped, ok := licenseMap[lic]; ok && mapped != "" {
			return mapped
		}

		return lic
	}

	licRef := "LicenseRef-" + sanitizeID(lic)
	if mapped, ok := licenseMap[licRef]; ok && mapped != "" {
		return mapped
	}

	return licRef
}

func mappedLicenseID(lic string, licenseMap map[string]string) string {
	if mapped := lookupLicenseMap(lic, licenseMap); mapped != "" {
		return mapped
	}

	// NormalizeForSPDX expressions for cases like Apache License 2.0" into "Apache-License-2.0"
	if mapped := lookupLicenseMap(strings.ReplaceAll(lic, "-", " "), licenseMap); mapped != "" {
		return mapped
	}

	return ""
}

func lookupLicenseMap(license string, licenseMap map[string]string) string {
	if mapped, ok := licenseMap[license]; ok && mapped != "" {
		return mapped
	}

	for key, mapped := range licenseMap {
		if strings.EqualFold(key, license) && mapped != "" {
			return mapped
		}
	}

	return ""
}

// canonicalSPDXException resolves a bare exception token to its SPDX-cased ID,
// which matters because the text is fetched from a case-sensitive URL. trivy
// exposes no canonical lookup for exceptions, only NormalizeForSPDX rewriting
// the right-hand side of a "WITH" — hence the synthetic expression.
func canonicalSPDXException(lic string) (string, bool) {
	if !expression.ValidateSPDXException(lic) {
		return "", false
	}

	parsed, err := expression.Normalize("MIT WITH "+lic, expression.NormalizeForSPDX)
	if err != nil {
		return lic, true
	}

	compound, ok := parsed.(expression.CompoundExpr)
	if !ok {
		return lic, true
	}

	return compound.Right().String(), true
}

// matchLicenseOverride checks if a PURL matches any entry in license-corrections.json.
// Keys are PURL prefixes: "pkg:golang/std" matches "pkg:golang/std@go1.25.3", and
// "pkg:golang/github.com/foo/bar" matches sub-packages like
// "pkg:golang/github.com/foo/bar/v2/sub@v2.1.0".
func matchLicenseOverride(purl string, overrides map[string]string) string {
	if overrides == nil {
		return ""
	}

	// Strip qualifiers (everything after "?") for cleaner matching.
	clean := purl
	if idx := strings.Index(clean, "?"); idx != -1 {
		clean = clean[:idx]
	}

	// Try exact match first.
	if id, ok := overrides[clean]; ok {
		return id
	}

	if module, version := GoModuleFromPURL(purl); module != "" {
		clean = "pkg:golang/" + module + "@" + version
		if id, ok := overrides[clean]; ok {
			return id
		}
	}

	// Strip version ("@...") before prefix matching.
	if idx := strings.LastIndex(clean, "@"); idx != -1 {
		clean = clean[:idx]
	}

	return matchLicensePrefix(clean, overrides)
}

func matchLicensePrefix(clean string, overrides map[string]string) string {
	// Check whether any override key is a prefix of the version-stripped PURL.
	// This handles sub-packages and Go major versions embedded in the path
	// (e.g. key "pkg:golang/github.com/nrdcg/oci-go-sdk" matches
	// "pkg:golang/github.com/nrdcg/oci-go-sdk/v65/common@v65.0.0").
	//
	// Several keys can match ("…/foo" and "…/foo/bar"); the longest wins. Returning
	// on the first hit would be non-deterministic, as map order is random.
	var bestKey, bestID string

	for key, id := range overrides {
		if clean != key && !strings.HasPrefix(clean, key+"/") {
			continue
		}

		if len(key) > len(bestKey) {
			bestKey, bestID = key, id
		}
	}

	return bestID
}

func firstNonEmpty(a string, b func() string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}

	return b()
}

// stripTrovePrefix removes a PyPI Trove classifier prefix
// (https://pypi.org/classifiers/) from s, returning the trailing
// human-readable license name (e.g. "Apache Software License"). It is a no-op
// when no known prefix is present.
//
// "Bare" meta-classifiers such as "License :: OSI Approved" (without a
// specific license after) carry no attribution value on their own and are
// reduced to the empty string so the caller can skip them.
func stripTrovePrefix(s string) string {
	bareMetaClassifiers := []string{
		"License :: OSI Approved",
		"License :: DFSG approved",
	}

	if slices.Contains(bareMetaClassifiers, s) {
		return ""
	}

	prefixes := []string{
		"License :: OSI Approved :: ",
		"License :: DFSG approved :: ",
		"License :: ",
	}

	for _, prefix := range prefixes {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			return strings.TrimSpace(rest)
		}
	}

	return s
}
