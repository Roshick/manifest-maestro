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

	capabilities := common.DefaultCapabilities.Copy()
	capabilities.APIVersions = append(capabilities.APIVersions, r.defaultKubernetesAPIVersions...)
	capabilities.APIVersions = append(capabilities.APIVersions, actualParameters.ApiVersions...)
	renderValues, err := util.ToRenderValues(helmChart.chart, allValues, options, capabilities)
	if err != nil {
		return nil, nil, err
	}

	var mergedValues map[string]any
	if values, ok := renderValues.AsMap()["Values"]; ok {
		copiedValues, copyErr := copyMergedValues(values)
		if copyErr != nil {
			return nil, nil, copyErr
		}
		mergedValues = copiedValues
	}
	metadata := &openapi.HelmRenderMetadata{
		ReleaseName:   options.Name,
		Namespace:     options.Namespace,
		ApiVersions:   capabilities.APIVersions,
		KubeVersion:   capabilities.KubeVersion.String(),
		HelmVersion:   capabilities.HelmVersion.Version,
		MergedValues:  mergedValues,
		ChartMetadata: helmChart.Metadata(),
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
	templateFiles := make(map[string]string)
	for key, value := range files {
		if (strings.HasSuffix(key, ".yaml") || strings.HasSuffix(key, ".yml")) && value != "" {
			templateFiles[key] = value
		}
	}

	hooks, manifests, err := v1rutil.SortManifests(
		templateFiles,
		capabilities.APIVersions,
		v1rutil.InstallOrder,
	)
	if err != nil {
		return nil, nil, err
	}
	parsedManifests := make([]openapi.Manifest, 0)
	for _, manifest := range manifests {
		parsedContent := make(map[string]any)
		if err = yaml.Unmarshal([]byte(manifest.Content), &parsedContent); err != nil {
			return nil, nil, err
		}
		if len(parsedContent) == 0 {
			continue
		}
		parsedManifests = append(parsedManifests, openapi.Manifest{
			Source:  new(manifest.Name),
			Content: parsedContent,
		})
	}
	if utils.DefaultIfNil(actualParameters.IncludeHooks, true) {
		for _, hook := range hooks {
			parsedContent := make(map[string]any)
			if err = yaml.Unmarshal([]byte(hook.Manifest), &parsedContent); err != nil {
				return nil, nil, err
			}
			if len(parsedContent) == 0 {
				continue
			}
			parsedManifests = append(parsedManifests, openapi.Manifest{
				Source:  new(hook.Name),
				Content: parsedContent,
			})
		}
	}

	return parsedManifests, metadata, nil
}

// copyMergedValues deep-copies the "Values" entry of the render values so the
// rendered manifests cannot alias the caller's merged values. It returns nil
// when the value is not a common.Values or the copy does not round-trip back
// to one, mirroring the previous tolerant behaviour.
func copyMergedValues(values any) (map[string]any, error) {
	typedValues, ok := values.(common.Values)
	if !ok {
		return nil, nil
	}
	valuesCopy, err := copystructure.Copy(typedValues)
	if err != nil {
		return nil, fmt.Errorf("failed to copy values: %w", err)
	}
	copiedValues, ok := valuesCopy.(common.Values)
	if !ok {
		return nil, nil
	}
	return copiedValues.AsMap(), nil
}
