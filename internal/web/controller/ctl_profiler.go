package controller

import (
	"context"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type ProfilerController struct{}

// NewProfilerController creates the controller for the profiler.
func NewProfilerController() *ProfilerController {
	return &ProfilerController{}
}

func (c *ProfilerController) WireUp(_ context.Context, r chi.Router) {
	r.Mount("/debug", middleware.Profiler())
}
