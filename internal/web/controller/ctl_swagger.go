package controller

import (
	"context"
	"net/http"

	"github.com/Roshick/go-autumn-web/auth"
	"github.com/go-chi/chi/v5"
	swagger "github.com/swaggo/http-swagger/v2"

	openapi "github.com/Roshick/manifest-maestro-api"
	"github.com/Roshick/manifest-maestro/internal/utils"
)

// NewSwaggerController creates the controller for the API documentation, which is only accessible
// with valid credentials. Without authFns, all requests are rejected.
func NewSwaggerController(authFns []auth.AuthorizationFn) *SwaggerController {
	return &SwaggerController{
		authFns: authFns,
	}
}

type SwaggerController struct {
	authFns []auth.AuthorizationFn
}

func (c *SwaggerController) WireUp(_ context.Context, r chi.Router) {
	requireAuth := auth.NewAuthorizationMiddleware(&auth.AuthorizationMiddlewareOptions{
		AuthorizationFns: c.authFns,
		ErrorResponse: &APIError{StatusCode: http.StatusUnauthorized, Error: openapi.Error{
			Title: utils.Ptr("Unauthorized"),
		}},
	})

	r.Group(func(r chi.Router) {
		r.With(requireAuth).Handle("/index.html", http.RedirectHandler("/swagger-ui/index.html", http.StatusPermanentRedirect))
		r.With(requireAuth).Route("/swagger-ui", func(r chi.Router) {
			r.Handle("/api/*", http.StripPrefix("/swagger-ui/", http.FileServer(http.FS(openapi.APIFs))))
			r.Get("/*", swagger.Handler(swagger.URL("api/openapi.yaml")))
		})
	})
}
