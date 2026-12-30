package helm

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

func statFile(t *testing.T, fileSystem *filesystem.FileSystem, path string) os.FileInfo {
	t.Helper()
	file, err := fileSystem.Open(path)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, file.Close())
	}()
	fileInfo, err := file.Stat()
	require.NoError(t, err)
	return fileInfo
}

func TestFlattenValues(t *testing.T) {
	t.Parallel()

	c := &Chart{}
	require.Nil(t, c.flattenValues(nil))

	values := map[string]string{"a": "1", "b": "two"}
	require.ElementsMatch(t, []string{"a=1", "b=two"}, c.flattenValues(&values))
}

func TestParseHelmIgnore_ExplicitFileGetsDefaultsOnTop(t *testing.T) {
	t.Parallel()

	fileSystem := filesystem.New()
	require.NoError(t, fileSystem.WriteFile("/chart/.helmignore", []byte("ignored.txt\n")))
	require.NoError(t, fileSystem.WriteFile("/chart/ignored.txt", []byte("x")))
	require.NoError(t, fileSystem.WriteFile("/chart/templates/.secret", []byte("x")))
	require.NoError(t, fileSystem.WriteFile("/chart/keep.txt", []byte("x")))

	rules, err := parseHelmIgnore(t.Context(), fileSystem, "/chart")
	require.NoError(t, err)

	ignoredFi := statFile(t, fileSystem, "/chart/ignored.txt")
	require.True(t, rules.Ignore("ignored.txt", ignoredFi), "the explicit rule must be honoured")

	// The default rules are added on top of an explicit ignore file:
	// dotfiles in templates/ are ignored even though the file does not
	// mention them.
	templateFi := statFile(t, fileSystem, "/chart/templates/.secret")
	require.True(t, rules.Ignore("templates/.secret", templateFi), "the default rules must still apply")

	keepFi := statFile(t, fileSystem, "/chart/keep.txt")
	require.False(t, rules.Ignore("keep.txt", keepFi))
}

func TestParseHelmIgnore_NoIgnoreFile_UsesOnlyDefaults(t *testing.T) {
	t.Parallel()

	fileSystem := filesystem.New()

	rules, err := parseHelmIgnore(t.Context(), fileSystem, "/chart")
	require.NoError(t, err)

	require.NoError(t, fileSystem.WriteFile("/chart/templates/.secret", []byte("x")))
	templateFi := statFile(t, fileSystem, "/chart/templates/.secret")
	require.True(t, rules.Ignore("templates/.secret", templateFi), "the defaults must apply without an ignore file")

	require.NoError(t, fileSystem.WriteFile("/chart/keep.txt", []byte("x")))
	keepFi := statFile(t, fileSystem, "/chart/keep.txt")
	require.False(t, rules.Ignore("keep.txt", keepFi))
}

func TestResolveLocalDependencies_NoLocalCandidateFallsBackToRemote(t *testing.T) {
	t.Parallel()

	fileSystem := filesystem.New()
	helmChart := &chart.Chart{Metadata: &chart.Metadata{
		Name:    "parent",
		Version: "1.0.0",
		Dependencies: []*chart.Dependency{
			{Name: "sub", Version: "1.0.0", Repository: "https://charts.example.com"},
		},
	}}

	p := &ChartProvider{}
	resolvedDeps, remoteDeps, err := p.resolveLocalDependencies(
		t.Context(), fileSystem, helmChart, "/chart", "/chart/charts",
	)
	require.NoError(t, err)
	require.Len(t, remoteDeps, 1)
	require.Equal(t, 0, remoteDeps[0].index)
	require.Equal(t, "sub", remoteDeps[0].dependency.Name)
	require.Empty(t, resolvedDeps[0])
}

func TestResolveLocalDependencies_LocalChartDirectoryWithMatchingVersionResolves(t *testing.T) {
	t.Parallel()

	fileSystem := filesystem.New()
	require.NoError(t, fileSystem.WriteFile(
		"/chart/charts/sub/Chart.yaml",
		[]byte("apiVersion: v2\nname: sub\nversion: 1.0.0\n"),
	))
	helmChart := &chart.Chart{Metadata: &chart.Metadata{
		Name:    "parent",
		Version: "1.0.0",
		Dependencies: []*chart.Dependency{
			{Name: "sub", Version: "1.0.0", Repository: "https://charts.example.com"},
		},
	}}

	p := &ChartProvider{}
	resolvedDeps, remoteDeps, err := p.resolveLocalDependencies(
		t.Context(), fileSystem, helmChart, "/chart", "/chart/charts",
	)
	require.NoError(t, err)
	require.Empty(t, remoteDeps)
	require.NotNil(t, resolvedDeps[0])
	require.Equal(t, "sub", resolvedDeps[0].Metadata.Name)
	require.Equal(t, "1.0.0", resolvedDeps[0].Metadata.Version)
}

func TestResolveLocalDependencies_VersionMismatchFallsBackToRemote(t *testing.T) {
	t.Parallel()

	fileSystem := filesystem.New()
	require.NoError(t, fileSystem.WriteFile(
		"/chart/charts/sub/Chart.yaml",
		[]byte("apiVersion: v2\nname: sub\nversion: 0.9.0\n"),
	))
	helmChart := &chart.Chart{Metadata: &chart.Metadata{
		Name:    "parent",
		Version: "1.0.0",
		Dependencies: []*chart.Dependency{
			{Name: "sub", Version: "1.0.0", Repository: "https://charts.example.com"},
		},
	}}

	p := &ChartProvider{}
	resolvedDeps, remoteDeps, err := p.resolveLocalDependencies(
		t.Context(), fileSystem, helmChart, "/chart", "/chart/charts",
	)
	require.NoError(t, err)
	require.Len(t, remoteDeps, 1, "a local chart with the wrong version must be fetched remotely")
	require.Equal(t, "sub", remoteDeps[0].dependency.Name)
	require.Empty(t, resolvedDeps[0])
}

func TestResolveLocalDependencies_InvalidDependencyMetadataFails(t *testing.T) {
	t.Parallel()

	fileSystem := filesystem.New()
	helmChart := &chart.Chart{Metadata: &chart.Metadata{
		Name:    "parent",
		Version: "1.0.0",
		Dependencies: []*chart.Dependency{
			nil, // helm's Dependency.Validate rejects nil nodes
		},
	}}

	p := &ChartProvider{}
	_, _, err := p.resolveLocalDependencies(t.Context(), fileSystem, helmChart, "/chart", "/chart/charts")
	require.Error(t, err)
}
