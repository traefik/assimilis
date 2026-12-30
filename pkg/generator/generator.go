package generator

import (
	"context"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed templates/*.gotpl data/*.json
var embedded embed.FS

// UnknownLicensesError indicates that some license expressions could not be resolved.
type UnknownLicensesError struct {
	IDs              []string
	CustomLicenseDir string
}

func (e UnknownLicensesError) Error() string {
	customDir := e.CustomLicenseDir
	if strings.TrimSpace(customDir) == "" {
		customDir = "<out-licenses-dir>/custom"
	}

	return fmt.Sprintf(
		"Unknown license expressions found. Map them to valid SPDX IDs in the license-map or add custom license texts under %s/<unknown_license>.txt.",
		customDir,
	)
}

// MissingLicensesError indicates that some components had no usable
// license information after applying normalization and overrides.
type MissingLicensesError struct {
	Components []string
}

func (e MissingLicensesError) Error() string {
	return "Missing license information found. Add an updated SBOM that includes these license blocks, or map them in license-corrections.json."
}

// Run executes the generator with the given configuration.
func Run(ctx context.Context, cfg Config) error {
	sbom, excludeComponents, licenseMap, licenseCorrections, spdxNames, err := loadInputs(ctx, cfg)
	if err != nil {
		return fmt.Errorf("failed to load inputs: %w", err)
	}

	if err = os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	if err = os.MkdirAll(cfg.OutLicensesDir, 0o755); err != nil {
		return fmt.Errorf("failed to create output licenses directory: %w", err)
	}

	model, err := buildModel(ctx, cfg, sbom, excludeComponents, licenseMap, licenseCorrections, spdxNames)
	if err != nil {
		return fmt.Errorf("failed to build model: %w", err)
	}

	htmlOut, err := renderHTML(cfg, embedded, model)
	if err != nil {
		return fmt.Errorf("failed to render HTML output: %w", err)
	}

	noticeOut, err := renderText(cfg, embedded, model)
	if err != nil {
		return fmt.Errorf("failed to render notice output: %w", err)
	}

	tpnDir := filepath.Join(cfg.OutDir, cfg.HTMLFileName)
	nDir := filepath.Join(cfg.OutDir, cfg.NoticeFileName)

	if err := writeText(tpnDir, htmlOut); err != nil {
		return fmt.Errorf("failed to write HTML output: %w", err)
	}

	if err := writeText(nDir, noticeOut); err != nil {
		return fmt.Errorf("failed to write notice output: %w", err)
	}

	fmt.Printf("Wrote:\n- %s\n- %s\n- %s/\n",
		tpnDir,
		nDir,
		cfg.OutLicensesDir,
	)

	return nil
}

// readJSONData reads a JSON file from an external path if provided, or falls back to the embedded default.
func readJSONData[T any](externalPath, embeddedPath string) (T, error) {
	if externalPath != "" {
		return readJSON[T](os.ReadFile, externalPath)
	}

	return readJSON[T](embedded.ReadFile, embeddedPath)
}

func loadInputs(ctx context.Context, cfg Config) (SBOM, Filters, map[string]string, map[string]string, map[string]string, error) {
	sbom, err := readJSON[SBOM](os.ReadFile, filepath.Join(cfg.SBOMPath, cfg.RepoName+".cdx.json"))
	if err != nil {
		return SBOM{}, Filters{}, nil, nil, nil, fmt.Errorf("failed to read SBOM: %w", err)
	}

	filters, err := readJSONData[Filters](cfg.FiltersPath, embeddedFiltersPath)
	if err != nil {
		return SBOM{}, Filters{}, nil, nil, nil, fmt.Errorf("failed to read filters: %w", err)
	}

	licenseMap, err := readJSONData[map[string]string](cfg.LicenseMapPath, embeddedLicenseMapPath)
	if err != nil {
		return SBOM{}, Filters{}, nil, nil, nil, fmt.Errorf("failed to read license map: %w", err)
	}

	licenseCorrections, err := readJSONData[map[string]string](cfg.LicenseCorrectionsPath, embeddedLicenseCorrectionsPath)
	if err != nil {
		return SBOM{}, Filters{}, nil, nil, nil, fmt.Errorf("failed to read license corrections: %w", err)
	}

	spdxNames, err := loadSpdxNameMap(ctx, cfg.SPDXVersion)
	if err != nil {
		return SBOM{}, Filters{}, nil, nil, nil, fmt.Errorf("failed to load SPDX names: %w", err)
	}

	return sbom, filters, licenseMap, licenseCorrections, spdxNames, nil
}

func shouldIgnoreComponent(c Component, filters Filters) bool {
	if shouldIgnorePURL(filters, c.PURL) {
		return true
	}

	if c.Supplier != nil {
		for _, re := range filters.Suppliers {
			if re.MatchString(c.Supplier.Name) {
				return true
			}
		}
	}

	return false
}

func buildModel(ctx context.Context, cfg Config, sbom SBOM, filters Filters, licenseMap, licenseCorrections, spdxNames map[string]string) (Model, error) {
	enricher, err := newCopyrightEnricher(cfg)
	if err != nil {
		return Model{}, fmt.Errorf("failed to load copyright corrections: %w", err)
	}

	byLicense, byKey, missing := buildIndex(sbom.Components, filters, licenseMap, licenseCorrections, enricher)

	if len(missing) > 0 {
		components := make([]string, 0, len(missing))
		for _, c := range missing {
			identifier := c.PURL
			if identifier == "" {
				identifier = c.Name
				if c.Version != "" {
					identifier += "@" + c.Version
				}
			}

			components = append(components, identifier)
		}

		return Model{}, MissingLicensesError{Components: components}
	}

	licenses, err := buildLicenseBlocks(ctx, cfg, byLicense, spdxNames)
	if err != nil {
		return Model{}, fmt.Errorf("failed to build license blocks: %w", err)
	}

	overview := buildOverview(licenses)

	notices := buildNotices(byKey)

	return Model{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Overview:    overview,
		Licenses:    licenses,
		Notices:     notices,
	}, nil
}

func buildOverview(licenses []LicenseBlock) []OverviewItem {
	overview := make([]OverviewItem, 0, len(licenses))
	for _, l := range licenses {
		overview = append(overview, OverviewItem{ID: l.ID, Name: l.Name, Count: len(l.UsedBy)})
	}

	sort.Slice(overview, func(i, j int) bool {
		if overview[i].Count != overview[j].Count {
			return overview[i].Count > overview[j].Count
		}

		return overview[i].ID < overview[j].ID
	})

	return overview
}

func buildNotices(byKey map[string]OutComponent) []OutComponent {
	notices := make([]OutComponent, 0, len(byKey))
	for _, c := range byKey {
		if strings.TrimSpace(c.Copyright) != "" {
			notices = append(notices, c)
		}
	}

	sort.Slice(notices, func(i, j int) bool {
		return sortComponents(notices[i], notices[j])
	})

	return notices
}

func buildLicenseBlocks(ctx context.Context, cfg Config, byLicense map[string][]OutComponent, spdxNames map[string]string) ([]LicenseBlock, error) {
	licenseIDs := make([]string, 0, len(byLicense))
	for id := range byLicense {
		licenseIDs = append(licenseIDs, id)
	}

	sort.Strings(licenseIDs)

	licenses := make([]LicenseBlock, 0, len(licenseIDs))

	var unknowns []string

	for _, id := range licenseIDs {
		comps := byLicense[id]
		sort.Slice(comps, func(i, j int) bool {
			return sortComponents(comps[i], comps[j])
		})

		name := spdxNames[id]
		if name == "" {
			name = id
			if tmp, ok := strings.CutPrefix(id, "LicenseRef-"); ok {
				name = strings.ReplaceAll(tmp, "-", " ") + " (custom license)"
			}
		}

		var text string

		t, errl := getLicenseText(ctx, cfg, id)
		if errl != nil {
			unknowns = append(unknowns, id)
			text = fmt.Sprintf("ERROR: Could not retrieve license text for %s: %v", id, errl)
		} else {
			text = t
		}

		licenses = append(licenses, LicenseBlock{
			ID:     id,
			Name:   name,
			Text:   text,
			UsedBy: comps,
		})
	}

	if len(unknowns) > 0 {
		return nil, UnknownLicensesError{
			IDs:              unknowns,
			CustomLicenseDir: filepath.Join(cfg.OutLicensesDir, "custom"),
		}
	}

	return licenses, nil
}

func buildIndex(components []Component, filters Filters, licenseMap, licenseCorrections map[string]string, enricher copyrightEnricher) (map[string][]OutComponent, map[string]OutComponent, []OutComponent) {
	byKey := map[string]OutComponent{}

	for _, c := range components {
		if shouldIgnoreComponent(c, filters) {
			continue
		}

		ids := normalizeLicenseIDs(c.Licenses, licenseMap)

		// Apply license-corrections.json: entries take priority over whatever the SBOM
		// reported, so they can both fill in absent licenses and correct wrong ones.
		if c.PURL != "" {
			if correction := matchLicenseOverride(c.PURL, licenseCorrections); correction != "" {
				ids = normalizeLicenseIDs([]LicenseChoice{{Expression: correction}}, licenseMap)
			}
		}

		out := OutComponent{
			Name:       c.Name,
			Version:    c.Version,
			PURL:       c.PURL,
			URL:        componentURLFromPurl(c.PURL),
			LicenseIDs: ids,
			Copyright:  enricher.enrich(c.PURL, c.Copyright),
		}

		mergeOrInsert(byKey, c, out)
	}

	// Indexed after the merge loop: a component occurring twice in the SBOM must
	// appear once per license, with the licenses of every occurrence.
	byLicense := map[string][]OutComponent{}

	for _, out := range byKey {
		for _, id := range out.LicenseIDs {
			byLicense[id] = append(byLicense[id], out)
		}
	}

	missing := make([]OutComponent, 0)

	for _, out := range byKey {
		if len(out.LicenseIDs) == 0 {
			missing = append(missing, out)
		}
	}

	return byLicense, byKey, missing
}

// sortComponents orders components by name, version, PURL, URL, copyright in
// turn. Concatenating these into one string would conflate boundaries — e.g.
// ("ab", "") and ("a", "b") would compare equal — so the comparison cascades
// field by field.
func sortComponents(a, b OutComponent) bool {
	if a.Name != b.Name {
		return a.Name < b.Name
	}

	if a.Version != b.Version {
		return a.Version < b.Version
	}

	if a.PURL != b.PURL {
		return a.PURL < b.PURL
	}

	if a.URL != b.URL {
		return a.URL < b.URL
	}

	return a.Copyright < b.Copyright
}

func mergeOrInsert(byKey map[string]OutComponent, c Component, out OutComponent) {
	key := c.PURL
	if key == "" {
		key = c.Name + "@" + c.Version
	}

	if existing, ok := byKey[key]; ok {
		existing.LicenseIDs = uniqSorted(append(existing.LicenseIDs, out.LicenseIDs...))
		if existing.Copyright == "" && out.Copyright != "" {
			existing.Copyright = out.Copyright
		}

		byKey[key] = existing

		return
	}

	byKey[key] = out
}
