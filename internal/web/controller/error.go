package controller

import (
	"context"
	"errors"
	"net/http"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/git"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/utils"
	aulogging "github.com/StephanHCB/go-autumn-logging"
	"github.com/go-chi/render"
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
	switch {
	case errors.As(err, new(*config.RedirectPolicyError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Helm repository redirect refused"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*helmremote.RepositoryNotFoundError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Helm repository not found"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*helmremote.RepositoryChartNotFoundError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Helm repository chart not found"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*helmremote.MissingProviderError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Helm repository provider missing"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*cache.InvalidHelmRepositoryURLError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Helm repository URL invalid"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*git.RepositoryURLInvalidError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Git repository URL invalid"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*git.RepositoryNotFoundError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Git repository not found"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*git.RepositoryReferenceNotFoundError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Git repository reference not found"),
			Detail: utils.Ptr(err.Error()),
		}})
	case errors.As(err, new(*helm.ChartReferenceInvalidError)):
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title:  utils.Ptr("Helm chart reference invalid"),
			Detail: utils.Ptr(err.Error()),
		}})
	// MM-04: the wrapped errors below can contain internal details such as
	// resolved filesystem paths. Log them server-side and return a generic
	// message to the client instead of reflecting err.Error().
	case errors.As(err, new(*helm.ChartBuildError)):
		aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("helm chart build failed")
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title: utils.Ptr("Failed to build Helm chart"),
		}})
	case errors.As(err, new(*helm.ChartRenderError)):
		aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("helm chart render failed")
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title: utils.Ptr("Failed to render Helm chart"),
		}})
	case errors.As(err, new(*kustomize.KustomizationRenderError)):
		aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("kustomize render failed")
		return render.Render(w, r, &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title: utils.Ptr("Failed to render Kustomize kustomization"),
		}})
	default:
		aulogging.Logger.Ctx(ctx).Error().WithErr(err).Printf("unhandled error occurred")
		return render.Render(w, r, &APIError{StatusCode: http.StatusInternalServerError, Error: openapi.Error{
			Title: utils.Ptr("Internal server error"),
		}})
	}
}
