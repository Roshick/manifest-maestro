package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Roshick/go-autumn-web/logging"
	"github.com/Roshick/go-autumn-web/metrics"
	"github.com/Roshick/go-autumn-web/resiliency"
	"github.com/Roshick/go-autumn-web/tracing"

	"github.com/Roshick/manifest-maestro/internal/web/controller"

	aulogging "github.com/StephanHCB/go-autumn-logging"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
)

type Controller interface {
	WireUp(ctx context.Context, r chi.Router)
}

// Default HTTP server timeouts and graceful shutdown grace period.
const (
	defaultReadTimeout         = 10 * time.Second
	defaultWriteTimeout        = 120 * time.Second
	defaultIdleTimeout         = 120 * time.Second
	defaultShutdownGracePeriod = 30 * time.Second

	// responseCompressionLevel is the gzip level used for responses; 5 is
	// chi's recommended balance between compression ratio and CPU.
	responseCompressionLevel = 5
)

type Server struct {
	primaryAddress  string
	applicationName string
	controllers     []Controller

	// maxConcurrentRequests is the ceiling for the number of requests processed at a time;
	// requests beyond it are rejected with 429. Guaranteed to be at least 1 by config validation.
	maxConcurrentRequests int

	Router chi.Router

	readTimeout  time.Duration
	writeTimeout time.Duration
	idleTimeout  time.Duration

	shutdownGracePeriod time.Duration
}

func NewServer(
	ctx context.Context,
	address string,
	primaryPort uint,
	applicationName string,
	maxConcurrentRequests int,
	controllers ...Controller,
) (*Server, error) {
	server := &Server{
		primaryAddress:        fmt.Sprintf("%s:%d", address, primaryPort),
		applicationName:       applicationName,
		controllers:           controllers,
		maxConcurrentRequests: maxConcurrentRequests,

		readTimeout:  defaultReadTimeout,
		writeTimeout: defaultWriteTimeout,
		idleTimeout:  defaultIdleTimeout,

		shutdownGracePeriod: defaultShutdownGracePeriod,
	}

	if err := server.WireUp(ctx); err != nil {
		return nil, err
	}
	return server, nil
}

func (s *Server) WireUp(ctx context.Context) error {
	if s.Router == nil {
		aulogging.Logger.Ctx(ctx).Info().Print("creating router and setting up filter chain")
		s.Router = chi.NewRouter()

		s.setupRootMiddlewares(ctx)
	}

	for _, c := range s.controllers {
		c.WireUp(ctx, s.Router)
	}

	return nil
}

func (s *Server) setupRootMiddlewares(_ context.Context) {
	// Ceiling on in-flight requests: beyond the configured limit, requests are rejected
	// immediately with 429 instead of piling up and exhausting server resources. The
	// config guarantees the limit is at least 1, so ThrottleWithOpts never panics here.
	s.Router.Use(middleware.ThrottleWithOpts(middleware.ThrottleOpts{
		Limit:      s.maxConcurrentRequests,
		StatusCode: http.StatusTooManyRequests,
	}))

	opts := logging.DefaultContextCancellationLoggerMiddlewareOptions()
	opts.Description = "server"
	s.Router.Use(logging.NewContextCancellationLoggerMiddleware(opts))

	s.Router.Use(logging.NewContextLoggerMiddleware(nil))

	s.Router.Use(tracing.NewRequestIDHeaderMiddleware(nil))
	s.Router.Use(tracing.NewRequestIDLoggerMiddleware(nil))

	s.Router.Use(otelchi.Middleware(s.applicationName, otelchi.WithRequestMethodInSpanName(true)))
	s.Router.Use(tracing.NewTracingLoggerMiddleware(nil))

	s.Router.Use(metrics.NewRequestMetricsMiddleware(nil))

	// Response bodies are JSON documents carrying rendered manifests, which
	// gzip well (typically 5-10x smaller). Only applied when the client
	// advertises support via Accept-Encoding. Placed outside the panic
	// recovery so compressed error responses stay intact.
	s.Router.Use(middleware.Compress(responseCompressionLevel))

	s.Router.Use(resiliency.NewPanicRecoveryMiddleware(&resiliency.PanicRecoveryMiddlewareOptions{
		ErrorResponse: &controller.APIError{
			StatusCode: http.StatusInternalServerError,
			Title:      "Internal server error",
		},
	}))
}

func (s *Server) NewServer(ctx context.Context, address string, router http.Handler) *http.Server {
	return &http.Server{
		Addr:         address,
		Handler:      router,
		ReadTimeout:  s.readTimeout,
		WriteTimeout: s.writeTimeout,
		IdleTimeout:  s.idleTimeout,
		BaseContext: func(_ net.Listener) context.Context {
			return ctx
		},
	}
}

// ErrDirtyShutdown is returned by Run when the server failed to shut down
// gracefully within the grace period: in-flight requests were abandoned.
var ErrDirtyShutdown = errors.New("dirty shutdown")

func (s *Server) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	srvPrimary := s.CreatePrimaryServer(ctx)

	// shutdownErr receives the outcome of the graceful shutdown so Run can
	// report it to the caller instead of terminating the process here: the
	// caller's deferred teardown still has to run to flush buffered telemetry.
	shutdownErr := make(chan error, 1)
	//nolint:gosec // the shutdown goroutine derives its timeout from context.Background on purpose: the server ctx is cancelled once Run returns, so the grace period must not inherit it
	go func() {
		<-sig // wait for signal notification
		aulogging.Logger.Ctx(ctx).Debug().Print("stopping services now")

		tCtx, tCancel := context.WithTimeout(context.Background(), s.shutdownGracePeriod)
		defer tCancel()

		if err := srvPrimary.Shutdown(tCtx); err != nil {
			aulogging.Logger.NoCtx().Error().WithErr(err).
				Printf("failed to shut down primary http web gracefully within %f seconds: %s", s.shutdownGracePeriod.Seconds(), err.Error())
			shutdownErr <- fmt.Errorf("%w: %w", ErrDirtyShutdown, err)
			return
		}
		shutdownErr <- nil
	}()

	if err := s.StartPrimaryServer(ctx, srvPrimary); err != nil {
		aulogging.Logger.Ctx(ctx).Error().WithErr(err).Print("failed to start primary server. BAILING OUT")
		return err
	}

	// The server stopped, which only happens through the shutdown goroutine
	// above; wait for its outcome.
	if err := <-shutdownErr; err != nil {
		return err
	}

	aulogging.Logger.Ctx(ctx).Info().Print("web layer torn down successfully")
	return nil
}
