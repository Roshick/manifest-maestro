package helm

import (
	"fmt"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	v2cutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/strvals"
	"sigs.k8s.io/yaml"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/utils"
	"github.com/Roshick/manifest-maestro/pkg/filesystem"
)

type Chart struct {
	chart      *chart.Chart
	fileSystem *filesystem.FileSystem
	targetPath string
	// unprocessedMetadata is captured before Helm processes dependencies, as processing replaces the names of
	// aliased subcharts with their aliases and drops disabled subcharts.
	unprocessedMetadata *openapi.HelmChartMetadata
}

func (c *Chart) DefaultValues() map[string]any {
	return c.chart.Values
}

func (c *Chart) Metadata() openapi.HelmChartMetadata {
	if c.unprocessedMetadata != nil {
		return constructProcessedMetadata(c.chart, *c.unprocessedMetadata)
	}
	return constructMetadata(c.chart, nil)
}

func (c *Chart) ProcessDependencies(values map[string]any) error {
	unprocessedMetadata := constructMetadata(c.chart, nil)
	if err := v2cutil.ProcessDependencies(c.chart, values); err != nil {
		return err
	}
	c.unprocessedMetadata = &unprocessedMetadata
	return nil
}

func constructMetadata(helmChart *chart.Chart, dependency *chart.Dependency) openapi.HelmChartMetadata {
	metadata := newMetadata(helmChart)
	if dependency != nil && dependency.Alias != "" {
		metadata.Alias = utils.Ptr(dependency.Alias)
	}

	used := make([]bool, len(helmChart.Metadata.Dependencies))
	for _, subChart := range helmChart.Dependencies() {
		var match *chart.Dependency
		for i, candidate := range helmChart.Metadata.Dependencies {
			if !used[i] && candidate != nil && candidate.Name == subChart.Name() {
				used[i] = true
				match = candidate
				break
			}
		}
		metadata.Dependencies = append(metadata.Dependencies, constructMetadata(subChart, match))
	}
	return metadata
}

func constructProcessedMetadata(
	helmChart *chart.Chart,
	unprocessed openapi.HelmChartMetadata,
) openapi.HelmChartMetadata {
	metadata := newMetadata(helmChart)
	metadata.Name = unprocessed.Name
	metadata.Alias = unprocessed.Alias

	used := make([]bool, len(unprocessed.Dependencies))
	for _, subChart := range helmChart.Dependencies() {
		subMetadata := constructMetadata(subChart, nil)
		for i, candidate := range unprocessed.Dependencies {
			if !used[i] && effectiveName(candidate) == subChart.Name() {
				used[i] = true
				subMetadata = constructProcessedMetadata(subChart, candidate)
				break
			}
		}
		metadata.Dependencies = append(metadata.Dependencies, subMetadata)
	}
	return metadata
}

func newMetadata(helmChart *chart.Chart) openapi.HelmChartMetadata {
	return openapi.HelmChartMetadata{
		Name:         helmChart.Metadata.Name,
		Version:      helmChart.Metadata.Version,
		AppVersion:   utils.Ptr(helmChart.Metadata.AppVersion),
		Dependencies: make([]openapi.HelmChartMetadata, 0, len(helmChart.Dependencies())),
	}
}

func effectiveName(metadata openapi.HelmChartMetadata) string {
	if metadata.Alias != nil && *metadata.Alias != "" {
		return *metadata.Alias
	}
	return metadata.Name
}

func (c *Chart) MergeValues(parameters openapi.HelmRenderParameters) (map[string]any, error) {
	values := utils.DeepMerge(parameters.ComplexValues, make(map[string]any))

	for _, fileName := range parameters.ValueFiles {
		filePath := c.fileSystem.Join(c.targetPath, fileName)
		if c.fileSystem.Exists(filePath) {
			valueFile, err := c.fileSystem.ReadFile(filePath)
			if err != nil {
				return nil, err
			}
			tmpValues := make(map[string]any)
			if err = yaml.Unmarshal(valueFile, &tmpValues); err != nil {
				return nil, err
			}
			// Later value files override earlier ones, like `helm template -f a.yaml -f b.yaml`.
			values = utils.DeepMerge(values, tmpValues)
		} else if parameters.IgnoreMissingValueFiles == nil || !*parameters.IgnoreMissingValueFiles {
			return nil, fmt.Errorf("repository is missing value file at '%s'", filePath)
		}
	}

	for _, value := range append(c.flattenValues(parameters.Values), parameters.ValuesFlat...) {
		if err := strvals.ParseInto(value, values); err != nil {
			return nil, err
		}
	}

	for _, value := range append(c.flattenValues(parameters.StringValues), parameters.StringValuesFlat...) {
		if err := strvals.ParseIntoString(value, values); err != nil {
			return nil, err
		}
	}

	return values, nil
}

func (c *Chart) flattenValues(values *map[string]string) []string {
	if values == nil {
		return nil
	}

	flattenedValues := make([]string, 0)
	for key, value := range *values {
		flattenedValues = append(flattenedValues, fmt.Sprintf("%s=%s", key, value))
	}
	return flattenedValues
}
