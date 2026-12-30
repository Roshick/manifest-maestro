package helmremote

import (
	"fmt"
	"net/url"
)

type RepositoryNotFoundError struct {
	repositoryURL string
}

func NewRepositoryNotFoundError(repositoryURL string) *RepositoryNotFoundError {
	return &RepositoryNotFoundError{
		repositoryURL: repositoryURL,
	}
}

func NewRepositoryNotFoundError2(repositoryURL *url.URL) *RepositoryNotFoundError {
	return &RepositoryNotFoundError{
		repositoryURL: repositoryURL.String(),
	}
}

func (e *RepositoryNotFoundError) Error() string {
	return fmt.Sprintf("helm repository '%s' does not exist", e.repositoryURL)
}

type RepositoryChartNotFoundError struct {
	chartURL string
}

func NewRepositoryChartNotFoundError(
	repositoryURL string,
	chartName string,
	chartVersion string,
) *RepositoryChartNotFoundError {
	return &RepositoryChartNotFoundError{
		chartURL: fmt.Sprintf("%s/%s:%s", repositoryURL, chartName, chartVersion),
	}
}

func NewRepositoryChartNotFoundError2(chartURL *url.URL) *RepositoryChartNotFoundError {
	return &RepositoryChartNotFoundError{
		chartURL: chartURL.String(),
	}
}

func (e *RepositoryChartNotFoundError) Error() string {
	return fmt.Sprintf("helm chart '%s' does not exist", e.chartURL)
}

type MissingProviderError struct {
	host   string
	scheme string
}

func NewMissingProviderError(
	chartURL *url.URL,
) *MissingProviderError {
	return &MissingProviderError{
		host:   chartURL.Host,
		scheme: chartURL.Scheme,
	}
}

func (e *MissingProviderError) Error() string {
	return fmt.Sprintf("missing provider for '%s' with scheme '%s'", e.host, e.scheme)
}
