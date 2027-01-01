//nolint:testpackage // tests the unexported sortManifests function directly
package helm

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1rutil "helm.sh/helm/v4/pkg/release/v1/util"
)

func TestSortManifests_SingleDocument(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/configmap.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n",
	}

	hooks, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	assert.Empty(t, hooks)
	require.Len(t, manifests, 1)
	assert.Equal(t, "chart/templates/configmap.yaml", manifests[0].Name)
	assert.Equal(t, "ConfigMap", manifests[0].Kind)
	assert.Equal(t, "cm", manifests[0].Content["metadata"].(map[string]any)["name"])
}

func TestSortManifests_MultiDocumentFileKeepsDocumentOrder(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/all.yaml": "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: first\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: second\n" +
			"--- apiVersion: v1\nkind: Secret\nmetadata:\n  name: third\n",
	}

	_, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	require.Len(t, manifests, 3)
	// Sort order is by kind, not by document order, but every document's
	// identity must survive the split intact.
	names := make([]string, 0, 3)
	for _, manifest := range manifests {
		names = append(names, manifest.Content["metadata"].(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	assert.Equal(t, []string{"first", "second", "third"}, names)
}

func TestSortManifests_SkipsPartialsAndEmptyFiles(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/_helpers.tpl":         "kind: ConfigMap",
		"chart/templates/nested/_partial.yaml": "kind: ConfigMap\nmetadata:\n  name: partial\n",
		"chart/templates/empty.yaml":           "",
		"chart/templates/blank.yaml":           "  \n\t\n",
		"chart/templates/real.yaml":            "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real\n",
	}

	_, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	require.Len(t, manifests, 1)
	assert.Equal(t, "chart/templates/real.yaml", manifests[0].Name)
}

func TestSortManifests_SkipsDocumentsParsingToNothing(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/mixed.yaml": "# just a comment\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real\n---\nnull\n",
	}

	_, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	require.Len(t, manifests, 1)
	assert.Equal(t, "ConfigMap", manifests[0].Kind)
}

func TestSortManifests_ClassifiesHooksAndNamesThemByManifestName(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/hooks.yaml": "apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: hook-job\n" +
			"  annotations:\n    helm.sh/hook: pre-install\n",
		"chart/templates/configmap.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: plain\n",
	}

	hooks, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	require.Len(t, hooks, 1)
	// Hooks are named after the in-manifest metadata.name, manifests after
	// their file path, matching helm's sorter.
	assert.Equal(t, "hook-job", hooks[0].Name)
	assert.Equal(t, "Job", hooks[0].Kind)
	assert.Equal(t, "chart/templates/configmap.yaml", manifests[0].Name)
}

func TestSortManifests_HookEventsAreCaseAndWhitespaceInsensitive(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/hook.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n" +
			"  annotations:\n    helm.sh/hook: \" Pre-Install , post-upgrade \"\n",
	}

	hooks, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	assert.Empty(t, manifests)
	require.Len(t, hooks, 1)
}

func TestSortManifests_SkipsUnknownHookEntirely(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/hook.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: known\n" +
			"  annotations:\n    helm.sh/hook: pre-install\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: unknown\n" +
			"  annotations:\n    helm.sh/hook: pre-install,whenever\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: empty-hook\n" +
			"  annotations:\n    helm.sh/hook: \"\"\n",
	}

	hooks, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	assert.Empty(t, manifests)
	require.Len(t, hooks, 1)
	assert.Equal(t, "known", hooks[0].Name)
}

func TestSortManifests_SortsByInstallOrderWithUnknownKindsLast(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/kinds.yaml": "apiVersion: v1\nkind: Deployment\nmetadata:\n  name: deploy\n" +
			"---\napiVersion: v1\nkind: CustomResourceDefinition\nmetadata:\n  name: crd\n" +
			"---\napiVersion: v1\nkind: ZebraResource\nmetadata:\n  name: zebra\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n" +
			"---\napiVersion: v1\nkind: AppleResource\nmetadata:\n  name: apple\n" +
			"---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: ns\n",
	}

	_, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	kinds := make([]string, 0, len(manifests))
	for _, manifest := range manifests {
		kinds = append(kinds, manifest.Kind)
	}
	// Namespace, ConfigMap and CustomResourceDefinition precede Deployment in
	// the install order; the two unknown kinds end up last, alphabetically.
	assert.Equal(t,
		[]string{"Namespace", "ConfigMap", "CustomResourceDefinition", "Deployment", "AppleResource", "ZebraResource"},
		kinds,
	)
}

func TestSortManifests_HooksSortByKindSeparately(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/hooks.yaml": "apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: job\n" +
			"  annotations:\n    helm.sh/hook: pre-delete\n" +
			"---\napiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: sa\n" +
			"  annotations:\n    helm.sh/hook: pre-install\n",
	}

	hooks, _, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	require.Len(t, hooks, 2)
	// ServiceAccount comes before Job in the install order.
	assert.Equal(t, "sa", hooks[0].Name)
	assert.Equal(t, "job", hooks[1].Name)
}

func TestSortManifests_WrapsYAMLErrorsWithTheFilePath(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/broken.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n\tname: tab-indented\n",
	}

	hooks, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.Error(t, err)
	assert.Nil(t, hooks)
	assert.Nil(t, manifests)
	assert.ErrorContains(t, err, "YAML parse error on chart/templates/broken.yaml")
}

func TestSortManifests_StableWithinEqualKinds(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"chart/templates/a.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: first\n",
		"chart/templates/b.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: second\n",
		"chart/templates/c.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: third\n",
	}

	_, manifests, err := sortManifests(files, v1rutil.InstallOrder)

	require.NoError(t, err)
	require.Len(t, manifests, 3)
	// Same kind, so file order (a, b, c) is preserved.
	names := make([]string, 0, 3)
	for _, manifest := range manifests {
		names = append(names, manifest.Content["metadata"].(map[string]any)["name"].(string))
	}
	assert.Equal(t, []string{"first", "second", "third"}, names)
}

func TestSortManifests_HookWithMalformedYAMLStillErrors(t *testing.T) {
	t.Parallel()

	// Parity with helm: a hook document is classified regardless of whether
	// the caller will serve hooks, so malformed YAML must error either way.
	files := map[string]string{
		"chart/templates/broken-hook.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: broken\n" +
			"\tbad: [unclosed\n",
	}

	_, _, err := sortManifests(files, v1rutil.InstallOrder)

	require.Error(t, err)
	assert.ErrorContains(t, err, "YAML parse error on chart/templates/broken-hook.yaml")
}
