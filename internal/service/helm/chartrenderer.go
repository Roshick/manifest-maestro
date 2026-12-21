package helm

import (
	"context"
	"fmt"
	"strings"

	"github.com/mitchellh/copystructure"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/engine"
	v1rutil "helm.sh/helm/v4/pkg/release/v1/util"
	"sigs.k8s.io/yaml"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/utils"
)

const (
	defaultReleaseName = "RELEASE-NAME"
	defaultNamespace   = "default"
)

type ChartRenderer struct {
	defaultKubernetesAPIVersions []string

	// renderEngine is a zero-config render engine reused across requests.
	// helm's engine.Engine only holds immutable configuration and
	// RenderWithContext builds all per-render template state fresh on each
	// call ("RenderWithContext can be called repeatedly on the same engine"),
	// so the engine carries no mutable state and is safe for concurrent use.
	renderEngine engine.Engine
}

func NewChartRenderer(defaultKubernetesAPIVersions []string) *ChartRenderer {
	return &ChartRenderer{
		defaultKubernetesAPIVersions: defaultKubernetesAPIVersions,
	}
}

func (r *ChartRenderer) Render(
	ctx context.Context,
	helmChart *Chart,
	parameters *openapi.HelmRenderParameters,
) ([]openapi.Manifest, *openapi.HelmRenderMetadata, error) {
	manifests, metadata, err := r.render(ctx, helmChart, parameters)
	if err != nil {
		return nil, nil, NewChartRenderError(err)
	}
	return manifests, metadata, nil
}

func (r *ChartRenderer) render(
	ctx context.Context,
	helmChart *Chart,
	parameters *openapi.HelmRenderParameters,
) ([]openapi.Manifest, *openapi.HelmRenderMetadata, error) {
	actualParameters := openapi.HelmRenderParameters{}
	if parameters != nil {
		actualParameters = *parameters
	}

	allValues, err := helmChart.MergeValues(actualParameters)
	if err != nil {
		return nil, nil, err
	}

	if err = helmChart.ProcessDependencies(allValues); err != nil {
		return nil, nil, err
	}

	options := common.ReleaseOptions{
		Name:      utils.DefaultIfEmpty(actualParameters.ReleaseName, defaultReleaseName),
		Namespace: utils.DefaultIfEmpty(actualParameters.Namespace, defaultNamespace),
	}
	capabilities := r.buildCapabilities(actualParameters)
	renderValues, err := util.ToRenderValues(helmChart.chart, allValues, options, capabilities)
	if err != nil {
		return nil, nil, err
	}
	metadata, err := buildRenderMetadata(options, capabilities, renderValues, helmChart)
	if err != nil {
		return nil, nil, err
	}

	files, err := r.renderEngine.RenderWithContext(ctx, helmChart.chart, renderValues)
	if err != nil {
		return nil, nil, err
	}
	if utils.DefaultIfNil(actualParameters.IncludeCRDs, true) {
		for _, crd := range helmChart.chart.CRDObjects() {
			files[crd.Filename] = string(crd.File.Data)
		}
	}

	hooks, manifests, err := v1rutil.SortManifests(
		filterTemplateFiles(files),
		capabilities.APIVersions,
		v1rutil.InstallOrder,
	)
	if err != nil {
		return nil, nil, err
	}

	parsedManifests := make([]openapi.Manifest, 0)
	for _, manifest := range manifests {
		parsedManifests, err = appendParsedManifest(parsedManifests, manifest.Content, manifest.Name)
		if err != nil {
			return nil, nil, err
		}
	}
	if utils.DefaultIfNil(actualParameters.IncludeHooks, true) {
		for _, hook := range hooks {
			parsedManifests, err = appendParsedManifest(parsedManifests, hook.Manifest, hook.Name)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	return parsedManifests, metadata, nil
}

// buildCapabilities copies helm's default capabilities and appends the
// renderer's default Kubernetes API versions and the per-request overrides.
func (r *ChartRenderer) buildCapabilities(parameters openapi.HelmRenderParameters) *common.Capabilities {
	capabilities := common.DefaultCapabilities.Copy()
	capabilities.APIVersions = append(capabilities.APIVersions, r.defaultKubernetesAPIVersions...)
	capabilities.APIVersions = append(capabilities.APIVersions, parameters.ApiVersions...)
	return capabilities
}

// buildRenderMetadata assembles the render metadata, deep-copying the
// merged values so the caller cannot alias them through the metadata.
func buildRenderMetadata(
	options common.ReleaseOptions,
	capabilities *common.Capabilities,
	renderValues common.Values,
	helmChart *Chart,
) (*openapi.HelmRenderMetadata, error) {
	var mergedValues map[string]any
	if values, ok := renderValues.AsMap()["Values"].(common.Values); ok {
		copiedValues, err := copyMergedValues(values)
		if err != nil {
			return nil, err
		}
		mergedValues = copiedValues
	}

	return &openapi.HelmRenderMetadata{
		ReleaseName:   options.Name,
		Namespace:     options.Namespace,
		ApiVersions:   capabilities.APIVersions,
		KubeVersion:   capabilities.KubeVersion.String(),
		HelmVersion:   capabilities.HelmVersion.Version,
		MergedValues:  mergedValues,
		ChartMetadata: helmChart.Metadata(),
	}, nil
}

// filterTemplateFiles keeps only non-empty YAML files from the rendered
// output, dropping files helm emits for other purposes.
func filterTemplateFiles(files map[string]string) map[string]string {
	templateFiles := make(map[string]string)
	for key, value := range files {
		if (strings.HasSuffix(key, ".yaml") || strings.HasSuffix(key, ".yml")) && value != "" {
			templateFiles[key] = value
		}
	}
	return templateFiles
}

// appendParsedManifest unmarshals a single rendered document and appends it
// to parsedManifests. Empty documents are skipped.
func appendParsedManifest(
	parsedManifests []openapi.Manifest,
	content string,
	name string,
) ([]openapi.Manifest, error) {
	parsedContent := make(map[string]any)
	if err := yaml.Unmarshal([]byte(content), &parsedContent); err != nil {
		return nil, err
	}
	if len(parsedContent) == 0 {
		return parsedManifests, nil
	}

	return append(parsedManifests, openapi.Manifest{
		Source:  new(name),
		Content: parsedContent,
	}), nil
}

// copyMergedValues deep-copies the given values so the rendered manifests
// cannot alias the caller's merged values.
func copyMergedValues(values common.Values) (map[string]any, error) {
	valuesCopy, err := copystructure.Copy(values)
	if err != nil {
		return nil, fmt.Errorf("failed to copy values: %w", err)
	}
	copiedValues, ok := valuesCopy.(common.Values)
	if !ok {
		return nil, fmt.Errorf("copied values are of unexpected type %T", valuesCopy)
	}
	return copiedValues.AsMap(), nil
}
