//nolint:testpackage // depends on the package-private newTestKustomization helper which needs unexported Kustomization fields
package kustomize

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKustomizationRenderer_Render_RejectsRemoteReferences(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("internal-secret"))
	}))
	defer srv.Close()

	kustomizations := map[string]map[string]string{
		"resource": {"kustomization.yaml": "resources:\n  - " + srv.URL + "/r.yaml\n"},
		"configmap file": {
			"kustomization.yaml": "configMapGenerator:\n  - name: c\n    files:\n      - key=" + srv.URL + "/f\n",
		},
		"configmap env": {
			"kustomization.yaml": "configMapGenerator:\n  - name: c\n    envs:\n      - " + srv.URL + "/e\n",
		},
		"patch":                 {"kustomization.yaml": "patches:\n  - path: " + srv.URL + "/p.yaml\n"},
		"patchesStrategicMerge": {"kustomization.yaml": "patchesStrategicMerge:\n  - " + srv.URL + "/p.yaml\n"},
		"patchesJson6902":       {"kustomization.yaml": "patchesJson6902:\n  - path: " + srv.URL + "/p.yaml\n"},
		"bases":                 {"kustomization.yaml": "bases:\n  - " + srv.URL + "/r.yaml\n"},
		"git":                   {"kustomization.yaml": "resources:\n  - git@github.com:org/repo.git\n"},
		"nested base": {
			"kustomization.yaml":      "resources:\n  - base\n",
			"base/kustomization.yaml": "resources:\n  - HTTPS://example.com/r.yaml\n",
		},
		"globbed sub-directory": {
			"kustomization.yaml":                "resources:\n  - overlays/*\n",
			"overlays/child/kustomization.yaml": "resources:\n  - " + srv.URL + "/r.yaml\n",
		},
		"multi-segment glob": {
			"kustomization.yaml":                         "resources:\n  - overlays/*/nested/*\n",
			"overlays/a/nested/child/kustomization.yaml": "resources:\n  - " + srv.URL + "/r.yaml\n",
		},
	}
	for desc, files := range kustomizations {
		_, err := NewKustomizationRenderer().Render(t.Context(), newTestKustomization(t, files), nil)
		require.ErrorContains(t, err, "only local files are supported", desc)
	}
	require.Zero(t, requests.Load())
}

func TestKustomizationRenderer_Render_AllowsURLsInNonPathFields(t *testing.T) {
	t.Parallel()
	kustomization := newTestKustomization(t, map[string]string{
		"kustomization.yaml": `commonAnnotations:
  link: https://example.com
resources:
  - deployment.yaml
`,
		"deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`,
	})

	manifests, err := NewKustomizationRenderer().Render(t.Context(), kustomization, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 1)
}
