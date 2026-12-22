//nolint:testpackage // builds the production Chart via unexported fields and tests the unexported copyMergedValues function
package helm

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	openapi "github.com/Roshick/manifest-maestro-api"
)

func newRenderTestChart() *Chart {
	c := newTestChart("renderchart", "0.1.0", nil)
	c.Values = map[string]any{"replicas": 1, "message": "hello"}
	c.Templates = []*common.File{
		{
			Name: "templates/configmap.yaml",
			Data: []byte("apiVersion: v1\n" +
				"kind: ConfigMap\n" +
				"metadata:\n" +
				"  name: test-configmap\n" +
				"data:\n" +
				"  replicas: {{ .Values.replicas | quote }}\n" +
				"  message: {{ .Values.message | quote }}\n"),
		},
	}
	return &Chart{chart: c}
}

func TestChartRenderer_Render_SimpleChart(t *testing.T) {
	t.Parallel()
	renderer := NewChartRenderer([]string{"v1"})

	manifests, metadata, err := renderer.Render(
		context.Background(),
		newRenderTestChart(),
		&openapi.HelmRenderParameters{
			ReleaseName: new("rel"),
			Namespace:   new("ns"),
		},
	)

	require.NoError(t, err)
	require.Len(t, manifests, 1)
	require.NotNil(t, manifests[0].Source)
	// SortManifests names each manifest after its template path.
	assert.Equal(t, "renderchart/templates/configmap.yaml", *manifests[0].Source)
	assert.Equal(t, map[string]any{
		"replicas": "1",
		"message":  "hello",
	}, manifests[0].Content["data"])
	require.NotNil(t, metadata)
	assert.Equal(t, "rel", metadata.ReleaseName)
	assert.Equal(t, "ns", metadata.Namespace)
	assert.Equal(t, "renderchart", metadata.ChartMetadata.Name)
}

// TestChartRenderer_Render_RepeatedRenders_ProduceSameResult guards the
// shared package-level engine: rendering the same chart twice must produce
// identical output, i.e. no template or function state leaks between renders.
func TestChartRenderer_Render_RepeatedRenders_ProduceSameResult(t *testing.T) {
	t.Parallel()
	renderer := NewChartRenderer(nil)
	helmChart := newRenderTestChart()

	first, _, err := renderer.Render(context.Background(), helmChart, nil)
	require.NoError(t, err)
	second, _, err := renderer.Render(context.Background(), helmChart, nil)
	require.NoError(t, err)

	assert.Equal(t, first, second)
}

// TestChartRenderer_Render_ConcurrentRenders_AreIsolated verifies that the
// shared engine is safe for concurrent use: parallel renders of independently
// loaded charts must all produce the expected, unmodified result (run with -race).
func TestChartRenderer_Render_ConcurrentRenders_AreIsolated(t *testing.T) {
	t.Parallel()
	renderer := NewChartRenderer(nil)

	const workers = 8
	var wg sync.WaitGroup
	results := make([][]openapi.Manifest, workers)
	errs := make([]error, workers)

	for i := range workers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			helmChart := newRenderTestChart()
			helmChart.chart.Values["replicas"] = i
			manifests, _, err := renderer.Render(context.Background(), helmChart, nil)
			results[i], errs[i] = manifests, err
		}(i)
	}
	wg.Wait()

	for i := range workers {
		require.NoError(t, errs[i])
		require.Len(t, results[i], 1)
		assert.Equal(t,
			map[string]any{
				"replicas": quoteInt(i),
				"message":  "hello",
			},
			results[i][0].Content["data"],
		)
	}
}

func TestCopyMergedValues_DeepCopiesValues(t *testing.T) {
	t.Parallel()
	original := common.Values{
		"replicas": 1,
		"nested":   common.Values{"message": "hello"},
	}

	copied, err := copyMergedValues(original)
	require.NoError(t, err)
	assert.Equal(t,
		map[string]any{"replicas": 1, "nested": common.Values{"message": "hello"}},
		copied,
	)

	original["replicas"] = 2
	assert.Equal(t, 1, copied["replicas"], "copied values must not alias the originals")
}

func quoteInt(i int) string {
	digits := ""
	if i == 0 {
		return "0"
	}
	for i > 0 {
		digits = string(rune('0'+i%10)) + digits
		i /= 10
	}
	return digits
}

var _ = chart.APIVersionV2 // keep chart import used if helpers change
