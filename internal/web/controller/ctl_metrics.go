package controller

import (
	"context"
	"net/http"

	"github.com/Roshick/go-autumn-web/auth"
	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/utils"
)

// NewMetricsController creates the controller for the Prometheus metrics endpoint, which is only
// accessible with valid credentials. Without authFns, all requests are rejected.
func NewMetricsController(authFns []auth.AuthorizationFn) *MetricsController {
	return &MetricsController{
		authFns: authFns,
	}
}

type MetricsController struct {
	authFns []auth.AuthorizationFn
}

func (c *MetricsController) WireUp(_ context.Context, r chi.Router) {
	requireAuth := auth.NewAuthorizationMiddleware(&auth.AuthorizationMiddlewareOptions{
		AuthorizationFns: c.authFns,
		ErrorResponse: &APIError{StatusCode: http.StatusUnauthorized, Error: openapi.Error{
			Title: utils.Ptr("Unauthorized"),
		}},
	})

	r.Group(func(r chi.Router) {
		r.With(requireAuth).Handle("/metrics", promhttp.Handler())
	})
}
