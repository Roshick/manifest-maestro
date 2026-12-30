package helmremotemock

import (
	"context"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/Roshick/manifest-maestro/internal/repository/helmremote"
)

// ChartMock implements cache.HelmChartRemote.
type ChartMock struct {
	GetChartCallCount atomic.Int32

	// FailWith, when set, is returned by GetChart instead of looking the chart
	// up, so tests can simulate remote failures.
	FailWith error

	mu     sync.RWMutex
	charts map[string][]byte
}

func NewChartMock() *ChartMock {
	return &ChartMock{
		charts: make(map[string][]byte),
	}
}

func (m *ChartMock) AddChart(chartURL string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.charts[chartURL] = data
}

func (m *ChartMock) GetChart(_ context.Context, chartURL *url.URL) ([]byte, error) {
	m.GetChartCallCount.Add(1)
	if m.FailWith != nil {
		return nil, m.FailWith
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	data, ok := m.charts[chartURL.String()]
	if !ok {
		// Production fidelity: helmremote.GetChart maps a chart 404 to
		// RepositoryChartNotFoundError, which the controller renders as 400.
		// Returning a mock-specific error type here would diverge from that.
		return nil, helmremote.NewRepositoryChartNotFoundError2(chartURL)
	}
	return data, nil
}

// IndexMock implements cache.HelmIndexRemote.
type IndexMock struct {
	GetIndexCallCount atomic.Int32

	// FailWith, when set, is returned by GetIndex instead of looking the index
	// up, so tests can simulate remote failures.
	FailWith error

	mu      sync.RWMutex
	indexes map[string][]byte
}

func NewIndexMock() *IndexMock {
	return &IndexMock{
		indexes: make(map[string][]byte),
	}
}

func (m *IndexMock) AddIndex(repoURL string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.indexes[repoURL] = data
}

func (m *IndexMock) GetIndex(_ context.Context, repoURL *url.URL) ([]byte, error) {
	m.GetIndexCallCount.Add(1)
	if m.FailWith != nil {
		return nil, m.FailWith
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	data, ok := m.indexes[repoURL.String()]
	if !ok {
		// Production fidelity: helmremote.GetIndex maps an index 404 to
		// RepositoryNotFoundError, which the controller renders as 400.
		// Returning a mock-specific error type here would diverge from that.
		return nil, helmremote.NewRepositoryNotFoundError2(repoURL)
	}
	return data, nil
}
