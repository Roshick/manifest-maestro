package helm

import (
	"fmt"
	"log/slog"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	v1rutil "helm.sh/helm/v4/pkg/release/v1/util"
	"sigs.k8s.io/yaml"
)

// manifestSeparator matches document separators between YAML documents,
// mirroring helm's own splitter regexp.
var manifestSeparator = regexp.MustCompile(`(?m)^---[ \t]*`)

// hookAnnotation is the metadata annotation marking a manifest as a helm hook.
const hookAnnotation = "helm.sh/hook"

// sortedManifest is a rendered document classified as a regular (non-hook)
// manifest. Content carries the parsed YAML, so callers never have to parse
// the document again.
type sortedManifest struct {
	// Name is the path of the file the document came from.
	Name string
	// Kind is the kind from the document head, empty when unset.
	Kind string
	// Content is the parsed document.
	Content map[string]any
}

// sortedHook is a rendered document classified as a helm hook.
type sortedHook struct {
	// Name is the in-manifest metadata.name, matching helm's hook naming.
	Name string
	// Kind is the kind from the document head, empty when unset.
	Kind string
	// Content is the parsed document.
	Content map[string]any
}

// sortManifests splits the rendered files into individual YAML documents and
// sorts them into hooks and regular manifests, following helm's manifest
// ordering semantics (v1rutil.SortManifests).
//
// Unlike helm's implementation, every document is parsed exactly once: the
// parsed document doubles as the sort head (kind, hook annotations) and as
// the content handed back to the caller. This removes one full YAML-to-JSON
// conversion per document and the per-comparison rebuild of the kind ordering
// map that helm performs inside its sort comparators.
//
// Hook events, weights and delete policies are deliberately not computed:
// they are irrelevant for serving rendered manifests and only matter to
// helm's install and upgrade machinery.
func sortManifests(
	files map[string]string,
	ordering v1rutil.KindSortOrder,
) ([]sortedHook, []sortedManifest, error) {
	var hooks []sortedHook
	var manifests []sortedManifest

	for _, filePath := range slices.Sorted(maps.Keys(files)) {
		content := files[filePath]

		// Skip partials, they are not resources of their own.
		if strings.HasPrefix(path.Base(filePath), "_") {
			continue
		}
		// Skip empty files.
		if strings.TrimSpace(content) == "" {
			continue
		}

		for _, document := range splitManifests(content) {
			parsed := make(map[string]any)
			if err := yaml.Unmarshal([]byte(document), &parsed); err != nil {
				return nil, nil, fmt.Errorf("YAML parse error on %s: %w", filePath, err)
			}
			// Documents that parse to nothing (comments, null) are not resources.
			if len(parsed) == 0 {
				continue
			}

			kind := manifestKind(parsed)
			hookValue, isHook, name := manifestHookInfo(parsed)
			if !isHook {
				manifests = append(manifests, sortedManifest{
					Name:    filePath,
					Kind:    kind,
					Content: parsed,
				})
				continue
			}

			if !hasKnownHookEvent(hookValue) {
				//nolint:sloglint // the application installs its logger as the default during wiring
				slog.Info("skipping unknown hooks", "hookTypes", hookValue)
				continue
			}

			hooks = append(hooks, sortedHook{
				Name:    name,
				Kind:    kind,
				Content: parsed,
			})
		}
	}

	positions := kindPositions(ordering)
	slices.SortStableFunc(hooks, func(a, b sortedHook) int {
		return compareByKind(a.Kind, b.Kind, positions)
	})
	slices.SortStableFunc(manifests, func(a, b sortedManifest) int {
		return compareByKind(a.Kind, b.Kind, positions)
	})

	return hooks, manifests, nil
}

// splitManifests splits a rendered file into its YAML documents, preserving
// the document order, mirroring helm's SplitManifests. Empty documents are
// dropped.
func splitManifests(content string) []string {
	documents := make([]string, 0)
	for _, document := range manifestSeparator.Split(strings.TrimLeftFunc(content, unicode.IsSpace), -1) {
		if strings.TrimSpace(document) == "" {
			continue
		}
		documents = append(documents, strings.TrimLeftFunc(document, unicode.IsSpace))
	}
	return documents
}

// manifestKind extracts the kind from a parsed document, treating any
// malformed head as absent.
func manifestKind(parsed map[string]any) string {
	kind, _ := parsed["kind"].(string)
	return kind
}

// manifestHookInfo reports whether the parsed document carries the hook
// annotation, and returns the annotation value and the in-manifest name.
func manifestHookInfo(parsed map[string]any) (string, bool, string) {
	metadata, _ := parsed["metadata"].(map[string]any)
	if metadata == nil {
		return "", false, ""
	}
	name, _ := metadata["name"].(string)
	annotations, _ := metadata["annotations"].(map[string]any)
	hookValue, isHook := annotations[hookAnnotation].(string)
	return hookValue, isHook, name
}

// hasKnownHookEvent reports whether every comma-separated hook annotation
// value is a known helm hook event. The event list mirrors the events map in
// helm's manifest sorter, including "test-success" kept for backward
// compatibility with helm 2. An empty value counts as unknown, matching
// helm's behaviour.
func hasKnownHookEvent(hookValue string) bool {
	for hookType := range strings.SplitSeq(hookValue, ",") {
		switch strings.ToLower(strings.TrimSpace(hookType)) {
		case "pre-install", "post-install", "pre-delete", "post-delete",
			"pre-upgrade", "post-upgrade", "pre-rollback", "post-rollback",
			"test", "test-success":
		default:
			return false
		}
	}
	return true
}

// kindPositions maps each known kind to its position in the ordering. The map
// is built once per sort instead of once per comparison, unlike helm.
func kindPositions(ordering v1rutil.KindSortOrder) map[string]int {
	positions := make(map[string]int, len(ordering))
	for index, kind := range ordering {
		positions[kind] = index
	}
	return positions
}

// compareByKind orders kinds by their position in the ordering. Unknown kinds
// sort last; two unknown kinds sort alphabetically; equal kinds keep their
// relative order (stable sort).
func compareByKind(kindA, kindB string, positions map[string]int) int {
	first, aok := positions[kindA]
	second, bok := positions[kindB]

	switch {
	case !aok && !bok:
		return strings.Compare(kindA, kindB)
	case !aok:
		return 1
	case !bok:
		return -1
	default:
		return first - second
	}
}
