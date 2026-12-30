package kustomize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"sigs.k8s.io/kustomize/api/krusty"

	openapi "github.com/Roshick/manifest-maestro-api"
)

// KustomizationRenderer renders Kustomize manifests.
//
// The kustomizer is shared across all render calls: krusty.Kustomizer is safe to
// reuse ("One may call Run any number of times, on any number of internal paths")
// and all of its mutable state (loader, KustTarget, ResMap) is allocated locally
// inside Run, while its Options and DepProvider are read-only. Sharing it amortizes
// the one-time kustomize/kyaml initialization cost per process instead of per render.
type KustomizationRenderer struct {
	kustomizer *krusty.Kustomizer
}

func NewKustomizationRenderer() *KustomizationRenderer {
	return &KustomizationRenderer{
		kustomizer: krusty.MakeKustomizer(krusty.MakeDefaultOptions()),
	}
}

func (k *KustomizationRenderer) Render(
	ctx context.Context,
	kustomization *Kustomization,
	parameters *openapi.KustomizeRenderParameters,
) ([]openapi.Manifest, error) {
	manifest, err := k.render(ctx, kustomization, parameters)
	if err != nil {
		return nil, NewKustomizationRenderError(err)
	}
	return manifest, nil
}

// render honors ctx cooperatively: krusty.Kustomizer does not accept a
// context, so cancellation is checked between the steps that do work (the
// injection loop and the build itself) instead of being threaded into
// kustomize.
func (k *KustomizationRenderer) render(
	ctx context.Context,
	kustomization *Kustomization,
	parameters *openapi.KustomizeRenderParameters,
) ([]openapi.Manifest, error) {
	actualParameters := openapi.KustomizeRenderParameters{}
	if parameters != nil {
		actualParameters = *parameters
	}

	for _, injection := range actualParameters.ManifestInjections {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := validateInjectionFileName(injection.FileName, kustomization.fileSystem.Separator); err != nil {
			return nil, err
		}

		fileContent, err := buildInjectionFileContent(injection.Manifests)
		if err != nil {
			return nil, err
		}

		err = kustomization.fileSystem.WriteFile(
			kustomization.fileSystem.Join(kustomization.targetPath, injection.FileName),
			fileContent,
		)
		if err != nil {
			return nil, err
		}
	}

	if err := rejectRemoteReferences(kustomization.fileSystem, kustomization.targetPath); err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	manifests, err := k.kustomizer.Run(kustomization.fileSystem, kustomization.targetPath)
	if err != nil {
		return nil, err
	}

	parsedManifests := make([]openapi.Manifest, 0)
	for _, content := range manifests.Resources() {
		// decodes the YAML node directly instead of converting it to YAML text and back
		parsedContent, innerErr := content.Map()
		if innerErr != nil {
			return nil, innerErr
		}
		parsedManifests = appendParsedKustomizeManifest(parsedManifests, parsedContent)
	}
	return parsedManifests, nil
}

// validateInjectionFileName checks that an injected manifest's file name is
// a non-empty single path component that cannot escape the target path.
func validateInjectionFileName(fileName string, separator string) error {
	if fileName == "" {
		return errors.New("filename cannot be empty")
	}
	if fileName == "." || fileName == ".." {
		return fmt.Errorf("filename cannot be '%s'", fileName)
	}
	if strings.Contains(fileName, separator) {
		return fmt.Errorf("filename cannot contain %s", separator)
	}
	return nil
}

// buildInjectionFileContent serializes injected manifests into the content of
// a single file. JSON is valid YAML and much cheaper to produce than YAML.
func buildInjectionFileContent(manifests []openapi.Manifest) ([]byte, error) {
	var fileContent []byte
	for i, manifest := range manifests {
		if i > 0 {
			fileContent = append(fileContent, "\n---\n"...)
		}
		jsonBytes, err := json.Marshal(manifest.Content)
		if err != nil {
			return nil, err
		}
		fileContent = append(fileContent, jsonBytes...)
	}
	return fileContent, nil
}

// appendParsedKustomizeManifest appends a parsed kustomize resource to
// parsedManifests, skipping empty resources.
func appendParsedKustomizeManifest(
	parsedManifests []openapi.Manifest,
	parsedContent map[string]any,
) []openapi.Manifest {
	if len(parsedContent) == 0 {
		return parsedManifests
	}

	return append(parsedManifests, openapi.Manifest{
		Content: parsedContent,
	})
}
