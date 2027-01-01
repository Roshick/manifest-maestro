package wiring

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	aucache "github.com/Roshick/go-autumn-synchronization/cache"
	"github.com/google/go-github/v94/github"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"

	"github.com/Roshick/manifest-maestro/internal/client"
	"github.com/Roshick/manifest-maestro/internal/service/cache"
	"github.com/Roshick/manifest-maestro/internal/web/controller"

	logging "github.com/Roshick/go-autumn-slog"
	aulogging "github.com/StephanHCB/go-autumn-logging"

	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/clock"
	augit "github.com/Roshick/manifest-maestro/internal/repository/git"
	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
	"github.com/Roshick/manifest-maestro/internal/service/helm"
	"github.com/Roshick/manifest-maestro/internal/service/kustomize"
	"github.com/Roshick/manifest-maestro/internal/web"
)

const (
	redisOperationTimeout = 3 * time.Second
	redisCooldown         = 30 * time.Second

	// telemetryShutdownTimeout bounds the flush of buffered metrics and spans
	// during teardown.
	telemetryShutdownTimeout = 10 * time.Second
)

type Clock interface {
	Now() time.Time
}

type ClientFactory interface {
	NewHTTPClient(clientName string, opts *client.HTTPClientOptions) (*http.Client, error)

	NewGitHubClient(
		appID int64,
		appInstallationID int64,
		privateKey *rsa.PrivateKey,
		opts *client.GitHubClientOptions,
	) (*github.Client, error)
}

type Git interface {
	cache.Git
}

type HelmRemote interface {
	cache.HelmIndexRemote
	cache.HelmChartRemote
}

type Application struct {
	// bootstrap
	Clock          Clock
	Logger         *slog.Logger
	ClientFactory  ClientFactory
	ApplicationCfg *config.ApplicationConfig

	// telemetry
	MetricsExporter *prometheus.Exporter
	MeterProvider   *metric.MeterProvider
	TracesExporter  *otlptrace.Exporter
	TracerProvider  *trace.TracerProvider

	// repositories (outgoing connectors)
	GitHubClient *github.Client
	Git          Git
	HelmRemote   HelmRemote

	// services (business logic)
	GitRepositoryCache    *cache.GitRepositoryCache
	HelmIndexCache        *cache.HelmIndexCache
	HelmChartCache        *cache.HelmChartCache
	HelmChartProvider     *helm.ChartProvider
	HelmChartRenderer     *helm.ChartRenderer
	KustomizationProvider *kustomize.KustomizationProvider
	KustomizationRenderer *kustomize.KustomizationRenderer

	// web stack
	// controllers (incoming connectors)
	HealthCtl   *controller.HealthController
	SwaggerCtl  *controller.SwaggerController
	MetricsCtl  *controller.MetricsController
	ProfilerCtl *controller.ProfilerController
	V1Ctl       *controller.V1Controller

	// server
	Server *web.Server
}

func NewApplication() *Application {
	return &Application{}
}

func (a *Application) Create(ctx context.Context) error {
	// bootstrap
	a.createClock(ctx)
	a.createClientFactory(ctx)
	if err := a.createLogging(ctx); err != nil {
		return fmt.Errorf("failed to set up logging: %w", err)
	}
	if err := a.loadApplicationConfig(ctx); err != nil {
		return fmt.Errorf("failed to load application config: %w", err)
	}
	a.setupTelemetry(ctx)

	// repositories (outgoing connectors)
	if err := a.createGitHub(ctx); err != nil {
		return fmt.Errorf("failed to set up github: %w", err)
	}
	if err := a.createGit(ctx); err != nil {
		return fmt.Errorf("failed to set up git: %w", err)
	}
	a.createHelmRemote(ctx)

	// services (business logic)
	if err := a.createGitRepositoryCache(ctx); err != nil {
		return fmt.Errorf("failed to set up git repository cache: %w", err)
	}
	a.createHelmIndexCache()
	if err := a.createHelmChartCache(ctx); err != nil {
		return fmt.Errorf("failed to set up helm chart cache: %w", err)
	}
	a.createHelmChartProvider(ctx)
	a.createHelmChartRenderer(ctx)
	a.createKustomizationProvider(ctx)
	a.createKustomizationRenderer(ctx)

	// web stack
	a.createHealthController(ctx)
	a.createSwaggerController(ctx)
	a.createMetricsController(ctx)
	a.createProfilerController(ctx)
	a.createV1Controller(ctx)

	if err := a.createServer(ctx); err != nil {
		return fmt.Errorf("failed to set up server: %w", err)
	}
	return nil
}

func (a *Application) Teardown(ctx context.Context, cancel context.CancelFunc) {
	defer cancel()

	// Teardown usually runs after the caller's context has been cancelled
	// (the signal handler cancels it before the deferred teardown), and
	// providers need a live context to flush their buffered signals. Detach
	// from the cancelled tree and bound the shutdown with a timeout.
	ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), telemetryShutdownTimeout)
	defer cancel()

	if a.MeterProvider != nil {
		if err := a.MeterProvider.Shutdown(ctx); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to shut down meter provider")
		}
	}

	if a.TracerProvider != nil {
		// TracerProvider.Shutdown flushes buffered spans and shuts down the
		// registered exporters, so the traces exporter needs no separate shutdown.
		if err := a.TracerProvider.Shutdown(ctx); err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).Printf("failed to shut down tracer provider")
		}
	}
}

func (a *Application) Run() int {
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		a.Teardown(ctx, cancel)
	}()

	if err := a.Create(ctx); err != nil {
		aulogging.Logger.Ctx(ctx).Error().WithErr(err).Printf("failed to create application")
		return config.ExitCodeCreateFailed
	}

	if err := a.Server.Run(ctx); err != nil {
		aulogging.Logger.Ctx(ctx).Error().WithErr(err).Printf("failed to run application")
		// A dirty shutdown abandons in-flight requests; report it with its
		// own exit code instead of the generic run failure.
		if errors.Is(err, web.ErrDirtyShutdown) {
			return config.ExitCodeDirtyShutdown
		}
		return config.ExitCodeRunFailed
	}

	return config.ExitCodeSuccess
}

func (a *Application) createClock(_ context.Context) {
	a.Clock = clock.New()
}

func (a *Application) createLogging(_ context.Context) error {
	var err error

	if a.Logger == nil {
		a.Logger, err = logging.NewLoggerFromEnv()
		if err != nil {
			return fmt.Errorf("failed to construct logger from environment: %w", err)
		}
	}

	slog.SetDefault(a.Logger)
	//nolint:reassign // go-autumn-logging documents its Logger global as the singleton to set at startup; that is the library's intended usage
	aulogging.Logger = logging.New()
	return nil
}

func (a *Application) loadApplicationConfig(_ context.Context) error {
	a.ApplicationCfg = config.NewApplicationConfig()
	if err := a.ApplicationCfg.ObtainValuesFromEnv(); err != nil {
		return fmt.Errorf("failed to obtain application config values from environment: %w", err)
	}

	slog.SetDefault(slog.Default().With("application", a.ApplicationCfg.ApplicationName))

	return nil
}

// setupTelemetry wires the metrics and tracing providers. Telemetry is
// best effort: any setup failure is logged as a warning and the application
// continues without that signal, so a misconfigured or unreachable collector
// can never take the API down.
func (a *Application) setupTelemetry(ctx context.Context) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	otelResource := sdkresource.NewSchemaless(semconv.ServiceNameKey.String(a.ApplicationCfg.ApplicationName))

	if a.MetricsExporter == nil {
		metricsExporter, err := prometheus.New()
		if err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).
				Print("failed to set up prometheus exporter, continuing without metrics")
			return
		}
		a.MetricsExporter = metricsExporter
	}
	if a.MeterProvider == nil {
		a.MeterProvider = metric.NewMeterProvider(
			metric.WithReader(a.MetricsExporter),
			metric.WithResource(otelResource),
		)
		otel.SetMeterProvider(a.MeterProvider)
	}

	if strings.EqualFold(a.ApplicationCfg.TracesExporter, config.TracesExporterNone) {
		return
	}
	if a.TracesExporter == nil {
		tracesExporter, err := otlptracegrpc.New(ctx)
		if err != nil {
			aulogging.Logger.Ctx(ctx).Warn().WithErr(err).
				Print("failed to set up otlp trace exporter, continuing without traces")
			return
		}
		a.TracesExporter = tracesExporter
	}
	if a.TracerProvider == nil {
		a.TracerProvider = trace.NewTracerProvider(
			trace.WithBatcher(a.TracesExporter),
			trace.WithResource(otelResource),
		)
		otel.SetTracerProvider(a.TracerProvider)
	}
}

func (a *Application) createClientFactory(_ context.Context) {
	if a.ClientFactory == nil {
		a.ClientFactory = client.NewFactory()
	}
}

func (a *Application) createGitHub(_ context.Context) error {
	var err error

	if a.GitHubClient == nil {
		a.GitHubClient, err = a.ClientFactory.NewGitHubClient(
			a.ApplicationCfg.GitHubAppID,
			a.ApplicationCfg.GitHubAppInstallationID,
			&a.ApplicationCfg.GitHubAppPrivateKey,
			nil,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *Application) createGit(_ context.Context) error {
	if a.Git == nil {
		authProvider := augit.NewGitHubAppAuthProvider(a.GitHubClient, a.ApplicationCfg.GitHubAppInstallationID)
		iGit, err := augit.New(authProvider.GetAuth)
		if err != nil {
			return err
		}
		a.Git = iGit
	}
	return nil
}

func (a *Application) createHelmRemote(_ context.Context) {
	if a.HelmRemote == nil {
		a.HelmRemote = helmremote.New(a.ApplicationCfg.HelmHostProviders)
	}
}

func (a *Application) createGitRepositoryCache(_ context.Context) error {
	if a.GitRepositoryCache == nil {
		refCache, err := createCache[string](a, "git-ref")
		if err != nil {
			return err
		}
		tarballCache, err := createCache[[]byte](a, "git-repository")
		if err != nil {
			return err
		}
		// Expanded files are per-instance derived data: sharing them through
		// Redis would cost a JSON round trip per access, which is exactly the
		// work this cache removes. The underlying tarball cache stays shared.
		filesCache := aucache.NewNativeCache[map[string][]byte]()
		a.GitRepositoryCache = cache.NewGitRepositoryCache(
			a.Git, refCache, tarballCache, filesCache,
			cache.WithReferenceCacheTTL(a.ApplicationCfg.GitReferenceCacheTTL),
		)
	}
	return nil
}

func (a *Application) createHelmIndexCache() {
	if a.HelmIndexCache == nil {
		// Parsed index lookups are immutable derived data, cached natively
		// per instance: parsing happens once per retention instead of on
		// every request. Sharing parsed structures through Redis would cost
		// a JSON round trip per access, so the index is fetched per instance
		// instead (once per retention, deduplicated across concurrent callers).
		indexCache := aucache.NewNativeCache[cache.IndexLookup]()
		a.HelmIndexCache = cache.NewHelmIndexCache(a.HelmRemote, indexCache)
	}
}

func (a *Application) createHelmChartCache(_ context.Context) error {
	if a.HelmChartCache == nil {
		chartCache, err := createCache[[]byte](a, "helm-chart")
		if err != nil {
			return err
		}
		// Expanded chart files are per-instance derived data: sharing them
		// through Redis would cost a JSON round trip per access, which is
		// exactly the work this cache removes. The underlying tarball cache
		// stays shared.
		filesCache := aucache.NewNativeCache[map[string][]byte]()
		a.HelmChartCache = cache.NewHelmChartCache(a.HelmRemote, a.HelmIndexCache, chartCache, filesCache)
	}
	return nil
}

func (a *Application) createHelmChartProvider(_ context.Context) {
	if a.HelmChartProvider == nil {
		a.HelmChartProvider = helm.NewChartProvider(a.HelmChartCache, a.GitRepositoryCache)
	}
}

func (a *Application) createHelmChartRenderer(_ context.Context) {
	if a.HelmChartRenderer == nil {
		apiVersions := a.ApplicationCfg.HelmDefaultKubernetesAPIVersions
		a.HelmChartRenderer = helm.NewChartRenderer(apiVersions)
	}
}

func (a *Application) createKustomizationProvider(_ context.Context) {
	if a.KustomizationProvider == nil {
		a.KustomizationProvider = kustomize.NewKustomizationProvider(a.GitRepositoryCache)
	}
}

func (a *Application) createKustomizationRenderer(_ context.Context) {
	if a.KustomizationRenderer == nil {
		a.KustomizationRenderer = kustomize.NewKustomizationRenderer()
	}
}

func (a *Application) createHealthController(_ context.Context) {
	a.HealthCtl = controller.NewHealthController()
}

func (a *Application) createSwaggerController(_ context.Context) {
	a.SwaggerCtl = controller.NewSwaggerController()
}

func (a *Application) createMetricsController(_ context.Context) {
	a.MetricsCtl = controller.NewMetricsController()
}

func (a *Application) createProfilerController(_ context.Context) {
	// The profiler exposes runtime internals and can be abused for resource
	// exhaustion, so it is only wired up when explicitly enabled; the field
	// stays nil otherwise and createServer skips nil controllers.
	if a.ApplicationCfg.EnableProfiler {
		a.ProfilerCtl = controller.NewProfilerController()
	}
}

func (a *Application) createV1Controller(_ context.Context) {
	a.V1Ctl = controller.NewV1Controller(
		a.Clock,
		a.HelmChartProvider,
		a.HelmChartRenderer,
		a.KustomizationProvider,
		a.KustomizationRenderer,
	)
}

func (a *Application) createServer(ctx context.Context) error {
	if a.Server == nil {
		var controllers []web.Controller
		controllers = append(controllers, a.HealthCtl, a.SwaggerCtl, a.MetricsCtl)
		if a.ProfilerCtl != nil {
			controllers = append(controllers, a.ProfilerCtl)
		}
		controllers = append(controllers, a.V1Ctl)

		server, err := web.NewServer(ctx,
			a.ApplicationCfg.ServerAddress, a.ApplicationCfg.ServerPrimaryPort,
			a.ApplicationCfg.ApplicationName,
			a.ApplicationCfg.ServerMaxConcurrentRequests,
			controllers...,
		)
		if err != nil {
			return err
		}
		a.Server = server
	}
	return nil
}

//nolint:unparam // error return kept for a stable constructor signature and future primary-cache errors
func createCache[T any](a *Application, namespace string) (aucache.Cache[T], error) {
	synchMethod := a.ApplicationCfg.SynchronizationMethod
	switch synchMethod {
	case config.SynchronizationMethodRedis:
		redisURL := a.ApplicationCfg.SynchronizationRedisURL
		redisPassword := a.ApplicationCfg.SynchronizationRedisPassword
		// Wrap the Redis cache so a slow or unreachable Redis degrades to
		// the in-memory cache instead of failing requests.
		return aucache.NewFallbackCache(
			namespace,
			func() (aucache.Cache[T], error) {
				return aucache.NewRedisCache[T](redisURL, redisPassword, namespace)
			},
			aucache.NewMemoryCache[T](),
			aucache.FallbackOptions{
				OperationTimeout: redisOperationTimeout,
				Cooldown:         redisCooldown,
			},
		), nil
	case config.SynchronizationMethodMemory, config.SynchronizationMethodUnknown:
		// Unknown is unreachable: env parsing rejects invalid values and
		// falls back to memory synchronization.
		return aucache.NewMemoryCache[T](), nil
	}
	panic("unreachable: all synchronization methods handled above")
}
