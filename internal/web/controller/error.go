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
	"github.com/Roshick/manifest-maestro/internal/repository/remote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
)

type APIError struct {
	openapi.Error

	StatusCode int `json:"-"`
}

func (e *APIError) Render(_ http.ResponseWriter, r *http.Request) error {
	render.Status(r, e.StatusCode)
	return nil
}

// errorCase describes how a typed error is rendered: which status code, which
// title, whether err.Error() may be reflected to the client, and an optional
// server-side log message for errors that must not be reflected.
type errorCase struct {
	target     any
	statusCode int
	logMsg     string
	title      string
	reflected  bool
}

// errorCases maps the typed errors the repository and service layers produce
// to their API representations. The order matters: the first match wins.
//
//nolint:gochecknoglobals // immutable lookup table for the error mapping
var errorCases = []errorCase{
	// The error types listed with reflected set to true may be described to the client in full.
	{
		target:     new(*config.RedirectPolicyError),
		statusCode: http.StatusBadRequest,
		title:      "Helm repository redirect refused",
		reflected:  true,
	},
	{
		target:     new(*helmremote.RepositoryNotFoundError),
		statusCode: http.StatusBadRequest,
		title:      "Helm repository not found",
		reflected:  true,
	},
	{
		target:     new(*helmremote.RepositoryChartNotFoundError),
		statusCode: http.StatusBadRequest,
		title:      "Helm repository chart not found",
		reflected:  true,
	},
	{
		target:     new(*helmremote.MissingProviderError),
		statusCode: http.StatusBadRequest,
		title:      "Helm repository provider missing",
		reflected:  true,
	},
	{
		target:     new(*cache.InvalidHelmRepositoryURLError),
		statusCode: http.StatusBadRequest,
		title:      "Helm repository URL invalid",
		reflected:  true,
	},
	{
		target:     new(*git.RepositoryURLInvalidError),
		statusCode: http.StatusBadRequest,
		title:      "Git repository URL invalid",
		reflected:  true,
	},
	{
		target:     new(*git.RepositoryNotFoundError),
		statusCode: http.StatusBadRequest,
		title:      "Git repository not found",
		reflected:  true,
	},
	{
		target:     new(*git.RepositoryReferenceNotFoundError),
		statusCode: http.StatusBadRequest,
		title:      "Git repository reference not found",
		reflected:  true,
	},
	{
		target:     new(*git.ReferenceNotACommitHashError),
		statusCode: http.StatusBadRequest,
		title:      "Git repository reference invalid",
		reflected:  true,
	},
	{
		target:     new(*remote.UnavailableError),
		statusCode: http.StatusBadGateway,
		logMsg:     "upstream remote failed to respond",
		title:      "Upstream failed to respond",
	},
	{
		target:     new(*helm.ChartReferenceInvalidError),
		statusCode: http.StatusBadRequest,
		title:      "Helm chart reference invalid",
		reflected:  true,
	},
	// The wrapped errors below can contain internal details such as resolved
	// filesystem paths. Log them server-side and return a generic message to
	// the client instead of reflecting err.Error().
	{
		target:     new(*helm.ChartBuildError),
		statusCode: http.StatusBadRequest,
		logMsg:     "helm chart build failed",
		title:      "Failed to build Helm chart",
	},
	{
		target:     new(*helm.ChartRenderError),
		statusCode: http.StatusBadRequest,
		logMsg:     "helm chart render failed",
		title:      "Failed to render Helm chart",
	},
	{
		target:     new(*kustomize.KustomizationRenderError),
		statusCode: http.StatusBadRequest,
		logMsg:     "kustomize render failed",
		title:      "Failed to render Kustomize kustomization",
	},
}

func handleError(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) {
	if innerErr := handleErrorWrapped(ctx, w, r, err); innerErr != nil {
		panic(innerErr)
	}
}

func handleErrorWrapped(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) error {
	for _, ec := range errorCases {
		if !errors.As(err, ec.target) {
			continue
		}
		if ec.logMsg != "" {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("%s", ec.logMsg)
		}
		return renderError(w, r, ec.statusCode, ec.title, ec.reflected, err)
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
	apiError := &APIError{StatusCode: statusCode, Title: title}
	if reflectDetail {
		apiError.Detail = new(err.Error())
	}
	return render.Render(w, r, apiError)
}
