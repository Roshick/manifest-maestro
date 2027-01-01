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

// logLevel is the severity a mapped error is logged at. Client-input errors
// (4xx caused by the request) are Info so they do not trigger warning-based
// alerts; problems that need operator attention or an upstream fix are Warn.
type logLevel int

const (
	logLevelInfo logLevel = iota
	logLevelWarn
)

// errorCase describes how a typed error is rendered: which status code, which
// title, whether err.Error() may be reflected to the client, at which level
// the error is logged server-side, and the log message.
type errorCase struct {
	// newTarget allocates a fresh errors.As target per call: errors.As writes
	// the matched error into its target, so the target must never be shared
	// between concurrent requests.
	newTarget  func() any
	statusCode int
	logLevel   logLevel
	logMsg     string
	title      string
	reflected  bool
}

// errorCases maps the typed errors the repository and service layers produce
// to their API representations. The order matters: the first match wins.
//
//nolint:gochecknoglobals // immutable lookup table for the error mapping
var errorCases = []errorCase{
	// Errors caused by the request itself are logged at Info so that
	// warning-based alerting stays quiet about bad client input. Errors that
	// need operator attention, point at a misconfigured provider, or
	// describe a failure of an upstream remote are logged at Warn.
	{
		newTarget:  func() any { return new(*config.RedirectPolicyError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelWarn,
		logMsg:     "helm repository redirect refused",
		title:      "Helm repository redirect refused",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*helmremote.RepositoryNotFoundError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "helm repository not found",
		title:      "Helm repository not found",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*helmremote.RepositoryChartNotFoundError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "helm chart not found",
		title:      "Helm repository chart not found",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*helmremote.MissingProviderError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelWarn,
		logMsg:     "helm repository provider missing",
		title:      "Helm repository provider missing",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*cache.InvalidHelmRepositoryURLError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "helm repository URL invalid",
		title:      "Helm repository URL invalid",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*git.RepositoryURLInvalidError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "git repository URL invalid",
		title:      "Git repository URL invalid",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*git.RepositoryNotFoundError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "git repository not found",
		title:      "Git repository not found",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*git.RepositoryReferenceNotFoundError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "git repository reference not found",
		title:      "Git repository reference not found",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*git.AuthenticationError) },
		statusCode: http.StatusBadGateway,
		logLevel:   logLevelWarn,
		logMsg:     "git authentication failed",
		title:      "Git authentication failed",
	},
	{
		newTarget:  func() any { return new(*git.ReferenceNotACommitHashError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "git repository reference invalid",
		title:      "Git repository reference invalid",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*utils.SourcePathInvalidError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "git source path invalid",
		title:      "Git source path invalid",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*helm.ChartReferenceInvalidError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelInfo,
		logMsg:     "helm chart reference invalid",
		title:      "Helm chart reference invalid",
		reflected:  true,
	},
	{
		newTarget:  func() any { return new(*cache.InvalidHelmIndexError) },
		statusCode: http.StatusBadGateway,
		logLevel:   logLevelWarn,
		logMsg:     "helm repository index invalid",
		title:      "Helm repository index invalid",
	},
	{
		newTarget:  func() any { return new(*remote.UnavailableError) },
		statusCode: http.StatusBadGateway,
		logLevel:   logLevelWarn,
		logMsg:     "upstream remote failed to respond",
		title:      "Upstream failed to respond",
	},
	// The errors below can contain internal details such as resolved
	// filesystem paths: they are logged server-side and their err.Error() is
	// not reflected to the client.
	{
		newTarget:  func() any { return new(*helm.ChartBuildError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelWarn,
		logMsg:     "helm chart build failed",
		title:      "Failed to build Helm chart",
	},
	{
		newTarget:  func() any { return new(*helm.ChartRenderError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelWarn,
		logMsg:     "helm chart render failed",
		title:      "Failed to render Helm chart",
	},
	{
		newTarget:  func() any { return new(*kustomize.KustomizationRenderError) },
		statusCode: http.StatusBadRequest,
		logLevel:   logLevelWarn,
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
		if !errors.As(err, ec.newTarget()) {
			continue
		}
		log := aulogging.Logger.Ctx(ctx)
		if ec.logLevel == logLevelWarn {
			log.Warn().WithErr(err).Printf("%s", ec.logMsg)
		} else {
			log.Info().WithErr(err).Printf("%s", ec.logMsg)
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
