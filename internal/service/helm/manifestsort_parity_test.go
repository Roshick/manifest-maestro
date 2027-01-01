//nolint:testpackage // tests the unexported sortManifests function against helm's exported sorter
package helm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	release "helm.sh/helm/v4/pkg/release/v1"
	v1rutil "helm.sh/helm/v4/pkg/release/v1/util"
	"sigs.k8s.io/yaml"
)

// sortManifestsParityCorpus contains rendered-file sets exercising the edge
// cases of helm's manifest sorter. For every entry the local sortManifests
// must classify, name and order documents exactly like
// v1rutil.SortManifests does.
//
// Inputs where helm's SimpleHead unmarshalling is stricter than parsing into
// a generic map (non-string annotation values, non-string metadata names) are
// deliberately excluded: the local sorter coerces those to absent instead of
// erroring, which is a documented divergence.
//
//nolint:gochecknoglobals // read-only test fixture, never mutated
var sortManifestsParityCorpus = map[string]map[string]string{
	"single-document": {
		"chart/templates/configmap.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n",
	},
	"multi-document-file": {
		"chart/templates/all.yaml": "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: first\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: second\n" +
			"--- apiVersion: v1\nkind: Secret\nmetadata:\n  name: third\n",
	},
	"partials-and-empty-files": {
		"chart/templates/_helpers.tpl":         "kind: ConfigMap",
		"chart/templates/nested/_partial.yaml": "kind: ConfigMap\nmetadata:\n  name: partial\n",
		"chart/templates/empty.yaml":           "",
		"chart/templates/blank.yaml":           "  \n\t\n",
		"chart/templates/real.yaml":            "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real\n",
	},
	"documents-parsing-to-nothing": {
		"chart/templates/mixed.yaml": "# just a comment\n---\nnull\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real\n",
	},
	"hook-without-name": {
		"chart/templates/hook.yaml": "apiVersion: batch/v1\nkind: Job\nmetadata:\n" +
			"  annotations:\n    helm.sh/hook: pre-install\n",
	},
	"known-hook-events": {
		"chart/templates/hooks.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: upper\n" +
			"  annotations:\n    helm.sh/hook: \" Pre-Install , POST-DELETE \"\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: legacy\n" +
			"  annotations:\n    helm.sh/hook: test-success\n",
	},
	"unknown-hooks-are-skipped": {
		"chart/templates/hooks.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: known\n" +
			"  annotations:\n    helm.sh/hook: pre-install\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: mixed\n" +
			"  annotations:\n    helm.sh/hook: pre-install,whenever\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: empty\n" +
			"  annotations:\n    helm.sh/hook: \"\"\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: unknown\n" +
			"  annotations:\n    helm.sh/hook: totally-made-up\n",
	},
	"other-annotations-stay-generic": {
		"chart/templates/annotated.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: annotated\n" +
			"  annotations:\n    owner: platform-team\n",
	},
	"kind-ordering-and-unknown-kinds": {
		"chart/templates/kinds.yaml": "apiVersion: v1\nkind: Deployment\nmetadata:\n  name: deploy\n" +
			"---\napiVersion: v1\nkind: ZebraResource\nmetadata:\n  name: zebra\n" +
			"---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: ns\n" +
			"---\napiVersion: v1\nkind: AppleResource\nmetadata:\n  name: apple\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n",
	},
	"missing-kind": {
		"chart/templates/kindless.yaml": "apiVersion: v1\nmetadata:\n  name: kindless\n",
	},
	"hooks-and-manifests-mixed": {
		"chart/templates/mixed.yaml": "apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: hook-job\n" +
			"  annotations:\n    helm.sh/hook: pre-delete\n" +
			"---\napiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: hook-sa\n" +
			"  annotations:\n    helm.sh/hook: pre-install\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: plain\n",
	},
	"multiple-files": {
		"a.yaml":            "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: from-a\n",
		"b-deployment.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: from-b\n",
	},
}

// sortManifestsErrorCorpus contains inputs both sorters must reject.
//
//nolint:gochecknoglobals // read-only test fixture, never mutated
var sortManifestsErrorCorpus = map[string]map[string]string{
	"tab-indentation": {
		"chart/templates/broken.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n\tname: tab\n",
	},
	"scalar-document": {
		"chart/templates/scalar.yaml": "just-a-scalar\n",
	},
	"unclosed-flow-sequence": {
		"chart/templates/unclosed.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  bad: [unclosed\n",
	},
	// Whitespace before the document separator is trimmed, but the remainder
	// stays indented, which is invalid YAML: both sorters must reject it.
	"indented-document-body": {
		"chart/templates/lead.yaml": "\n\n  ---\n  apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: lead\n",
	},
}

// TestSortManifests_ParityWithHelm guards the hand-rolled replacement of
// helm's SortManifests: a renovate bump of helm that changes the sorter's
// classification, naming or ordering semantics must fail here instead of
// silently changing rendered responses.
func TestSortManifests_ParityWithHelm(t *testing.T) {
	t.Parallel()

	for name, files := range sortManifestsParityCorpus {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			helmHooks, helmManifests, helmErr := v1rutil.SortManifests(files, nil, v1rutil.InstallOrder)
			ourHooks, ourManifests, ourErr := sortManifests(files, v1rutil.InstallOrder)

			require.NoError(t, helmErr)
			require.NoError(t, ourErr)
			assert.Equal(t,
				helmSortSignature(t, helmHooks, helmManifests),
				sortManifestSignature(ourHooks, ourManifests),
			)
		})
	}
}

// TestSortManifests_ErrorParityWithHelm asserts both sorters reject the same
// malformed inputs.
func TestSortManifests_ErrorParityWithHelm(t *testing.T) {
	t.Parallel()

	for name, files := range sortManifestsErrorCorpus {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, _, helmErr := v1rutil.SortManifests(files, nil, v1rutil.InstallOrder)
			_, _, ourErr := sortManifests(files, v1rutil.InstallOrder)

			require.Error(t, helmErr, "helm rejected the input, the local sorter must too")
			assert.Error(t, ourErr)
		})
	}
}

// helmSortSignature renders helm's sorter result as comparable tuples in
// output order. Hooks and manifests stay in separate lists, mirroring how the
// renderer consumes them; documents helm keeps but that parse to nothing
// (comments, null) are dropped, matching the local sorter.
func helmSortSignature(t *testing.T, hooks []*release.Hook, manifests []v1rutil.Manifest) []string {
	t.Helper()

	signature := make([]string, 0, len(hooks)+len(manifests))
	for _, hook := range hooks {
		signature = append(signature, "hook:"+hook.Kind+"|"+hook.Name)
	}
	for _, manifest := range manifests {
		parsed := make(map[string]any)
		// helm already parsed every document successfully, so this cannot fail.
		require.NoError(t, yaml.Unmarshal([]byte(manifest.Content), &parsed))
		if len(parsed) == 0 {
			continue
		}
		kind := ""
		if manifest.Head != nil {
			kind = manifest.Head.Kind
		}
		signature = append(signature, "manifest:"+kind+"|"+manifest.Name)
	}
	return signature
}

// sortManifestSignature renders the local sorter result the same way.
func sortManifestSignature(hooks []sortedHook, manifests []sortedManifest) []string {
	signature := make([]string, 0, len(hooks)+len(manifests))
	for _, hook := range hooks {
		signature = append(signature, "hook:"+hook.Kind+"|"+hook.Name)
	}
	for _, manifest := range manifests {
		signature = append(signature, "manifest:"+manifest.Kind+"|"+manifest.Name)
	}
	return signature
}
