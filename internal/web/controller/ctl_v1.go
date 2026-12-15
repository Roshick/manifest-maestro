package controller

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	"github.com/Roshick/go-autumn-web/auth"
	"github.com/Roshick/go-autumn-web/logging"
	"github.com/Roshick/go-autumn-web/validation"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/utils"
	"github.com/go-chi/render"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/go-chi/chi/v5"
)

// maxRequestBodySize limits request bodies, which mainly consist of values and manifest injections.
const maxRequestBodySize = 32 << 20

type V1Controller struct {
	clock   Clock
	authFns []auth.AuthorizationFn

	helmChartProvider     *helm.ChartProvider
	helmChartRenderer     *helm.ChartRenderer
	kustomizationProvider *kustomize.KustomizationProvider
	kustomizationRenderer *kustomize.KustomizationRenderer
}

type Clock interface {
	Now() time.Time
}

// NewV1Controller creates the controller for the REST API. Requests are always authorized; if
// authFns is empty, all requests are rejected (fail-closed).
func NewV1Controller(
	clock Clock,
	authFns []auth.AuthorizationFn,
	helmChartProvider *helm.ChartProvider,
	helmChartRenderer *helm.ChartRenderer,
	kustomizationProvider *kustomize.KustomizationProvider,
	kustomizationRenderer *kustomize.KustomizationRenderer,
) *V1Controller {
	return &V1Controller{
		clock:                 clock,
		authFns:               authFns,
		helmChartProvider:     helmChartProvider,
		helmChartRenderer:     helmChartRenderer,
		kustomizationProvider: kustomizationProvider,
		kustomizationRenderer: kustomizationRenderer,
	}
}

func (c *V1Controller) WireUp(_ context.Context, r chi.Router) {
	malformedBodyOptions := &validation.ContextRequestBodyMiddlewareOptions{
		ErrorResponse: &APIError{StatusCode: http.StatusBadRequest, Error: openapi.Error{
			Title: utils.Ptr("Malformed body"),
		}},
	}

	r.Group(func(r chi.Router) {
		r.Use(logging.NewRequestLoggerMiddleware(nil))
		r.Use(auth.NewAuthorizationMiddleware(&auth.AuthorizationMiddlewareOptions{
			AuthorizationFns: c.authFns,
			ErrorResponse: &APIError{StatusCode: http.StatusUnauthorized, Error: openapi.Error{
				Title: utils.Ptr("Unauthorized"),
			}},
		}))
		r.Use(limitRequestBodySize)
		r.Route("/rest/api/v1", func(r chi.Router) {
			r.Route("/helm/actions", func(r chi.Router) {
				r.With(validation.NewContextRequestBodyMiddleware[openapi.HelmListChartsAction](malformedBodyOptions)).
					Post("/list-charts", c.helmActionsListCharts)
				r.With(validation.NewContextRequestBodyMiddleware[openapi.HelmListChartVersionsAction](malformedBodyOptions)).
					Post("/list-chart-versions", c.helmActionsListChartVersions)
				r.With(validation.NewContextRequestBodyMiddleware[openapi.HelmGetChartMetadataAction](malformedBodyOptions)).
					Post("/get-chart-metadata", c.helmActionsGetChartMetadata)
				r.With(validation.NewContextRequestBodyMiddleware[openapi.HelmRenderChartAction](malformedBodyOptions)).
					Post("/render-chart", c.helmActionsRenderChart)
			})
			r.Route("/kustomize/actions", func(r chi.Router) {
				r.With(validation.NewContextRequestBodyMiddleware[openapi.KustomizeRenderKustomizationAction](malformedBodyOptions)).
					Post("/render-kustomization", c.kustomizeRenderKustomization)
			})
		})
	})
}

func (c *V1Controller) helmActionsListCharts(w http.ResponseWriter, r *http.Request) {
	// ctx := r.Context()

	// action := validation.RequestBodyFromContext[openapi.HelmListChartsAction](ctx)

	if err := render.Render(w, r, &APIError{StatusCode: http.StatusInternalServerError, Error: openapi.Error{
		Title: utils.Ptr("Internal server error"),
	}}); err != nil {
		panic(err)
	}
}

func (c *V1Controller) helmActionsListChartVersions(w http.ResponseWriter, r *http.Request) {
	// ctx := r.Context()

	// action := validation.RequestBodyFromContext[openapi.HelmListChartVersionsAction](ctx)

	if err := render.Render(w, r, &APIError{StatusCode: http.StatusInternalServerError, Error: openapi.Error{
		Title: utils.Ptr("Internal server error"),
	}}); err != nil {
		panic(err)
	}
}

func (c *V1Controller) helmActionsGetChartMetadata(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	action := validation.RequestBodyFromContext[openapi.HelmGetChartMetadataAction](ctx)
	helmChart, err := c.helmChartProvider.GetHelmChart(ctx, action.Reference)
	if err != nil {
		handleError(ctx, w, r, err)
		return
	}

	render.JSON(w, r, openapi.HelmGetChartMetadataActionResponse{
		DefaultValues: helmChart.DefaultValues(),
	})
}

func (c *V1Controller) helmActionsRenderChart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	action := validation.RequestBodyFromContext[openapi.HelmRenderChartAction](ctx)

	helmChart, err := c.helmChartProvider.GetHelmChart(ctx, action.Reference)
	if err != nil {
		handleError(ctx, w, r, err)
		return
	}

	manifests, metadata, err := c.helmChartRenderer.Render(ctx, helmChart, action.Parameters)
	if err != nil {
		handleError(ctx, w, r, err)
		return
	}

	render.JSON(w, r, openapi.HelmRenderChartActionResponse{
		Manifests: manifests,
		Metadata:  metadata,
	})
}

func (c *V1Controller) kustomizeRenderKustomization(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	action := validation.RequestBodyFromContext[openapi.KustomizeRenderKustomizationAction](ctx)

	kustomization, err := c.kustomizationProvider.GetKustomization(ctx, action.Reference)
	if err != nil {
		handleError(ctx, w, r, err)
		return
	}

	manifests, err := c.kustomizationRenderer.Render(ctx, kustomization, action.Parameters)
	if err != nil {
		handleError(ctx, w, r, err)
		return
	}

	render.JSON(w, r, openapi.KustomizeRenderKustomizationActionResponse{
		Manifests: manifests,
	})
}

func limitRequestBodySize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// MM-05: enforce the limit here instead of via http.MaxBytesReader.
		// A MaxBytesReader violation surfaces as a generic JSON decode error,
		// which the request-body middleware renders as 400 "Malformed body".
		// Oversized bodies are now rejected with a proper 413 before the body
		// is decoded.
		buf, readErr := io.ReadAll(io.LimitReader(r.Body, maxRequestBodySize+1))
		if readErr == nil && len(buf) > maxRequestBodySize {
			render.Render(w, r, &APIError{
				StatusCode: http.StatusRequestEntityTooLarge,
				Error: openapi.Error{
					Title: utils.Ptr("Payload Too Large"),
				},
			})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(buf))
		next.ServeHTTP(w, r)
	})
}
