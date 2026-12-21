package controller

import (
	"context"
	"errors"
	"net/http"

	aulogging "github.com/StephanHCB/go-autumn-logging"
	"github.com/go-chi/render"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/git"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/utils"
)

type APIError struct {
	openapi.Error

	StatusCode int `json:"-"`
}

func (e *APIError) Render(_ http.ResponseWriter, r *http.Request) error {
	render.Status(r, e.StatusCode)
	return nil
}

func handleError(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) {
	if innerErr := handleErrorWrapped(ctx, w, r, err); innerErr != nil {
		panic(innerErr)
	}
}

func handleErrorWrapped(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) error {
	type errorCase struct {
		target    any
		logMsg    string
		title     string
		reflected bool
	}

	// The error types listed with reflected set to true may be described to the client in full.
	errorCases := []errorCase{
		{target: new(*config.RedirectPolicyError), title: "Helm repository redirect refused", reflected: true},
		{target: new(*helmremote.RepositoryNotFoundError), title: "Helm repository not found", reflected: true},
		{
			target:    new(*helmremote.RepositoryChartNotFoundError),
			title:     "Helm repository chart not found",
			reflected: true,
		},
		{target: new(*helmremote.MissingProviderError), title: "Helm repository provider missing", reflected: true},
		{target: new(*cache.InvalidHelmRepositoryURLError), title: "Helm repository URL invalid", reflected: true},
		{target: new(*git.RepositoryURLInvalidError), title: "Git repository URL invalid", reflected: true},
		{target: new(*git.RepositoryNotFoundError), title: "Git repository not found", reflected: true},
		{
			target:    new(*git.RepositoryReferenceNotFoundError),
			title:     "Git repository reference not found",
			reflected: true,
		},
		{target: new(*helm.ChartReferenceInvalidError), title: "Helm chart reference invalid", reflected: true},
		// The wrapped errors below can contain internal details such as resolved
		// filesystem paths. Log them server-side and return a generic message to
		// the client instead of reflecting err.Error().
		{target: new(*helm.ChartBuildError), logMsg: "helm chart build failed", title: "Failed to build Helm chart"},
		{target: new(*helm.ChartRenderError), logMsg: "helm chart render failed", title: "Failed to render Helm chart"},
		{
			target: new(*kustomize.KustomizationRenderError),
			logMsg: "kustomize render failed",
			title:  "Failed to render Kustomize kustomization",
		},
	}

	for _, ec := range errorCases {
		if !errors.As(err, ec.target) {
			continue
		}
		if ec.logMsg != "" {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("%s", ec.logMsg)
		}
		return renderError(w, r, http.StatusBadRequest, ec.title, ec.reflected, err)
	}

	aulogging.Logger.Ctx(ctx).Error().WithErr(err).Printf("unhandled error occurred")
	return renderError(w, r, http.StatusInternalServerError, "Internal server error", false, err)
}

// renderError renders an APIError response, reflecting err.Error() as the error detail
// when reflectDetail is true.
func renderError(
	w http.ResponseWriter,
	r *http.Request,
	statusCode int,
	title string,
	reflectDetail bool,
	err error,
) error {
	apiError := &APIError{StatusCode: statusCode, Title: utils.Ptr(title)}
	if reflectDetail {
		apiError.Detail = utils.Ptr(err.Error())
	}
	return render.Render(w, r, apiError)
}
