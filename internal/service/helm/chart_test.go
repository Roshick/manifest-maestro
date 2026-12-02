package helm

import (
	"testing"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	chart "helm.sh/helm/v4/pkg/chart/v2"
)

func newTestChart(name, version string, dependencies []*chart.Dependency, subCharts ...*chart.Chart) *chart.Chart {
	c := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion:   chart.APIVersionV2,
			Name:         name,
			Version:      version,
			Dependencies: dependencies,
		},
		Values: map[string]any{},
	}
	c.SetDependencies(subCharts...)
	return c
}

// newAliasTestChart builds:
//
//	parent
//	├── common (alias: first)
//	│   └── library (alias: lib)
//	├── common (alias: second, condition: second.enabled)
//	└── other
func newAliasTestChart() *Chart {
	newCommon := func() *chart.Chart {
		return newTestChart("common", "1.0.0",
			[]*chart.Dependency{{Name: "library", Version: "3.0.0", Alias: "lib"}},
			newTestChart("library", "3.0.0", nil),
		)
	}
	parent := newTestChart("parent", "0.1.0",
		[]*chart.Dependency{
			{Name: "common", Version: "1.0.0", Alias: "first"},
			{Name: "common", Version: "1.0.0", Alias: "second", Condition: "second.enabled"},
			{Name: "other", Version: "2.0.0"},
		},
		newCommon(),
		newCommon(),
		newTestChart("other", "2.0.0", nil),
	)
	return &Chart{chart: parent}
}

func aliasOf(metadata openapi.HelmChartMetadata) string {
	if metadata.Alias == nil {
		return ""
	}
	return *metadata.Alias
}

func TestChart_Metadata_SeparatesNameAndAlias(t *testing.T) {
	metadata := newAliasTestChart().Metadata()

	assert.Equal(t, "parent", metadata.Name)
	assert.Nil(t, metadata.Alias)
	require.Len(t, metadata.Dependencies, 3)

	assert.Equal(t, "common", metadata.Dependencies[0].Name)
	assert.Equal(t, "first", aliasOf(metadata.Dependencies[0]))
	assert.Equal(t, "common", metadata.Dependencies[1].Name)
	assert.Equal(t, "second", aliasOf(metadata.Dependencies[1]))
	assert.Equal(t, "other", metadata.Dependencies[2].Name)
	assert.Nil(t, metadata.Dependencies[2].Alias)

	require.Len(t, metadata.Dependencies[0].Dependencies, 1)
	assert.Equal(t, "library", metadata.Dependencies[0].Dependencies[0].Name)
	assert.Equal(t, "lib", aliasOf(metadata.Dependencies[0].Dependencies[0]))
}

func TestChart_Metadata_AfterProcessingDependencies_KeepsOriginalNames(t *testing.T) {
	helmChart := newAliasTestChart()

	require.NoError(t, helmChart.ProcessDependencies(map[string]any{
		"second": map[string]any{"enabled": false},
	}))
	metadata := helmChart.Metadata()

	assert.Equal(t, "parent", metadata.Name)
	require.Len(t, metadata.Dependencies, 2)

	assert.Equal(t, "common", metadata.Dependencies[0].Name)
	assert.Equal(t, "first", aliasOf(metadata.Dependencies[0]))
	assert.Equal(t, "1.0.0", metadata.Dependencies[0].Version)
	assert.Equal(t, "other", metadata.Dependencies[1].Name)
	assert.Nil(t, metadata.Dependencies[1].Alias)

	require.Len(t, metadata.Dependencies[0].Dependencies, 1)
	assert.Equal(t, "library", metadata.Dependencies[0].Dependencies[0].Name)
	assert.Equal(t, "lib", aliasOf(metadata.Dependencies[0].Dependencies[0]))
}
