package helmremote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"helm.sh/helm/v4/pkg/getter"

	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote/errcode"

	"github.com/Roshick/manifest-maestro/internal/config"
	"github.com/Roshick/manifest-maestro/internal/repository/remote"
)

//nolint:gochecknoglobals // package-level tracer, safe for concurrent use
var tracer = otel.Tracer("github.com/Roshick/manifest-maestro/internal/repository/helmremote")

type HelmRemote struct {
	hostProviders config.HelmHostProviders
}

func New(hostProviders config.HelmHostProviders) *HelmRemote {
	return &HelmRemote{hostProviders: hostProviders}
}

func (r *HelmRemote) GetIndex(ctx context.Context, repositoryURL *url.URL) ([]byte, error) {
	ctx, span := tracer.Start(ctx, "helmremote.get-index",
		trace.WithAttributes(attribute.String("helm.repository_url", repositoryURL.String())))
	defer span.End()
	indexBytes, err := r.getIndex(ctx, repositoryURL)
	remote.RecordSpanError(span, &err)
	return indexBytes, err
}

func (r *HelmRemote) getIndex(ctx context.Context, repositoryURL *url.URL) ([]byte, error) {
	if repositoryURL.Scheme != "http" && repositoryURL.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme: %s", repositoryURL.Scheme)
	}

	providers, ok := r.hostProviders[repositoryURL.Host]
	if !ok {
		return nil, NewMissingProviderError(repositoryURL)
	}

	urlGetter, err := providers.ByScheme(repositoryURL.Scheme)
	if err != nil {
		return nil, NewMissingProviderError(repositoryURL)
	}

	indexURL := repositoryURL.Clone()
	indexURL.Path = filepath.Join(repositoryURL.Path, "index.yaml")
	chartBuffer, err := fetch(ctx, urlGetter, indexURL.String())
	if err != nil {
		if repositoryNotFound(err) {
			return nil, NewRepositoryNotFoundError2(repositoryURL)
		}
		if isUpstreamFailure(err) {
			return nil, remote.NewUnavailableError(repositoryURL.String(), err)
		}
		return nil, err
	}

	return chartBuffer.Bytes(), nil
}

// isUpstreamFailure classifies a getter error as a remote availability
// failure: transport-level errors, an HTTP 5xx answer from the remote, or a
// registry refusal to authenticate or authorize (401, 403), which is an
// operator-side configuration problem rather than bad client input.
func isUpstreamFailure(err error) bool {
	if remote.IsUpstreamFailure(err) {
		return true
	}
	if statusErr, ok := errors.AsType[*config.RemoteStatusError](err); ok {
		return statusErr.StatusCode >= http.StatusInternalServerError
	}
	if errResp, ok := errors.AsType[*errcode.ErrorResponse](err); ok {
		if errResp.StatusCode >= http.StatusInternalServerError {
			return true
		}
		if errResp.StatusCode == http.StatusUnauthorized || errResp.StatusCode == http.StatusForbidden {
			return true
		}
	}
	return false
}

// isChartNotFound classifies an OCI getter error as "chart does not exist":
// either an invalid reference in the chart URL (oras wraps
// [errdef.ErrInvalidReference]) or a registry 404 for the manifest or the
// repository.
func isChartNotFound(err error) bool {
	if errors.Is(err, errdef.ErrInvalidReference) {
		return true
	}
	if errResp, ok := errors.AsType[*errcode.ErrorResponse](err); ok {
		return errResp.StatusCode == http.StatusNotFound
	}
	return false
}

// repositoryNotFound classifies a getter error as "repository not found":
// either the typed 404 status from the HTTP getter or helm's plain-text 404.
func repositoryNotFound(err error) bool {
	if statusErr, ok := errors.AsType[*config.RemoteStatusError](err); ok {
		return statusErr.StatusCode == http.StatusNotFound
	}
	return strings.HasSuffix(err.Error(), "404 Not Found")
}

func (r *HelmRemote) GetChart(ctx context.Context, chartURL *url.URL) ([]byte, error) {
	ctx, span := tracer.Start(ctx, "helmremote.get-chart",
		trace.WithAttributes(attribute.String("helm.chart_url", chartURL.String())))
	defer span.End()
	chartBytes, err := r.getChart(ctx, chartURL)
	remote.RecordSpanError(span, &err)
	return chartBytes, err
}

func (r *HelmRemote) getChart(ctx context.Context, chartURL *url.URL) ([]byte, error) {
	providers, ok := r.hostProviders[chartURL.Host]
	if !ok {
		return nil, NewMissingProviderError(chartURL)
	}

	urlGetter, err := providers.ByScheme(chartURL.Scheme)
	if err != nil {
		return nil, NewMissingProviderError(chartURL)
	}

	chartBuffer, err := fetch(ctx, urlGetter, chartURL.String())
	if err != nil {
		// Check upstream failures first: oras wraps transport-level errors
		// (timeouts, connection resets, 5xx answers) in *oras.CopyError too,
		// so matching the copy error alone would misclassify them as a 400.
		if isUpstreamFailure(err) {
			return nil, remote.NewUnavailableError(chartURL.String(), err)
		}
		if isChartNotFound(err) {
			return nil, NewRepositoryChartNotFoundError2(chartURL)
		}
		return nil, err
	}

	return chartBuffer.Bytes(), nil
}

// contextGetter is implemented by getters that honor a caller context, so
// request cancellation and deadlines abort the in-flight fetch. helm's own
// getters (e.g. the OCI getter) do not accept contexts and fall back to Get.
type contextGetter interface {
	GetWithContext(ctx context.Context, href string, opts ...getter.Option) (*bytes.Buffer, error)
}

// fetch calls the getter, preferring its context-aware variant when it has one.
func fetch(ctx context.Context, g getter.Getter, href string) (*bytes.Buffer, error) {
	if contextGetterImpl, ok := g.(contextGetter); ok {
		return contextGetterImpl.GetWithContext(ctx, href)
	}
	return g.Get(href)
}

func (r *HelmRemote) Write(_ []byte) (int, error) {
	return 0, nil
}
