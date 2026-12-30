package config

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"helm.sh/helm/v4/pkg/getter"
)

// maxRedirectCount bounds the number of redirects followed for a single request.
const maxRedirectCount = 5

// defaultMaxResponseSize caps the response body of a single chart-repo fetch.
// Helm's getter.DefaultMaxHTTPResponseSize is 1 GiB, which is far above what a
// chart tarball or index ever needs and would let a hostile or misconfigured
// repository buffer gigabytes in memory.
const defaultMaxResponseSize int64 = 64 << 20 // 64 MiB

// redirectSafeHTTPGetter implements getter.Getter for the HTTP(S) schemes without
// following cross-host redirects. Helm's HTTP getter uses a plain [http.Client] with
// no CheckRedirect policy, so an allow-listed chart repository can answer with a
// redirect to an arbitrary host (e.g. a cloud metadata endpoint or a cluster-internal
// service) and turn the host allow-list into no restriction at all. This getter only
// follows redirects that stay on the same scheme and host, so the allow-list cannot
// be bypassed.
type redirectSafeHTTPGetter struct {
	username string
	password string

	// maxResponseSize caps the response body of a single fetch; oversized
	// bodies are rejected instead of buffered in memory.
	maxResponseSize int64

	once      sync.Once
	transport http.RoundTripper
}

func newRedirectSafeHTTPGetter(username, password string) *redirectSafeHTTPGetter {
	return &redirectSafeHTTPGetter{
		username:        username,
		password:        password,
		maxResponseSize: defaultMaxResponseSize,
	}
}

// Get fetches the content of href without a caller context. Prefer
// [redirectSafeHTTPGetter.GetWithContext] so request cancellation and deadlines
// reach the in-flight HTTP fetch.
func (g *redirectSafeHTTPGetter) Get(href string, opts ...getter.Option) (*bytes.Buffer, error) {
	return g.GetWithContext(context.Background(), href, opts...)
}

// GetWithContext fetches the content of href, aborting when ctx is cancelled
// or its deadline passes. Redirects are followed at most maxRedirectCount
// times and only if the redirect target keeps the scheme and host of the
// previous request.
func (g *redirectSafeHTTPGetter) GetWithContext(
	ctx context.Context,
	href string,
	_ ...getter.Option,
) (*bytes.Buffer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, href, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "manifest-maestro")
	// The credentials belong to the host the provider was configured for; the
	// redirect policy above ensures they are never sent to a different host.
	if g.username != "" && g.password != "" {
		req.SetBasicAuth(g.username, g.password)
	}

	client := &http.Client{
		Transport:     g.sharedTransport(),
		Timeout:       getter.DefaultHTTPTimeout * time.Second,
		CheckRedirect: sameHostRedirect,
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &RemoteStatusError{StatusCode: resp.StatusCode, Status: resp.Status, URL: href}
	}

	// Mirror Helm's own behavior of refusing to buffer oversized response
	// bodies (its error text is matched by the test below).
	limited := io.LimitReader(resp.Body, g.maxResponseSize+1)
	buf := bytes.NewBuffer(nil)
	if _, err = buf.ReadFrom(limited); err != nil {
		return nil, fmt.Errorf("failed to read response body of %s: %w", href, err)
	}
	if int64(buf.Len()) > g.maxResponseSize {
		return nil, errors.New("response body too large")
	}
	return buf, nil
}

// RedirectPolicyError marks a fetch that was refused by the redirect policy
// (cross-host redirect or too many hops). The caller supplied a URL whose
// behavior triggers the policy, so it maps to a 4xx rather than a 500.
type RedirectPolicyError struct {
	Reason string
}

func (e *RedirectPolicyError) Error() string { return e.Reason }

// RemoteStatusError marks a fetch where the remote answered with a non-200
// HTTP status. The status code is kept as a field so callers can classify it
// (e.g. 5xx as an upstream failure) instead of parsing the message.
type RemoteStatusError struct {
	StatusCode int
	Status     string
	URL        string
}

func (e *RemoteStatusError) Error() string {
	return fmt.Sprintf("failed to fetch %s : %s", e.URL, e.Status)
}

// sameHostRedirect is an [http.Client] CheckRedirect policy: it stops the redirect
// chain as soon as the target does not have the same scheme and host as the
// request that triggered it.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirectCount {
		return &RedirectPolicyError{
			Reason: fmt.Sprintf("too many redirects while fetching %s", req.URL),
		}
	}
	if len(via) == 0 {
		return fmt.Errorf("unexpected empty redirect chain for %s", req.URL)
	}
	previous := via[len(via)-1].URL
	if req.URL.Scheme != previous.Scheme || req.URL.Host != previous.Host {
		return &RedirectPolicyError{
			Reason: fmt.Sprintf("refusing redirect from %s://%s to %s://%s: redirects to other hosts are not allowed",
				previous.Scheme, previous.Host, req.URL.Scheme, req.URL.Host),
		}
	}
	return nil
}

// sharedTransport lazily builds the shared transport, instrumented with
// OpenTelemetry so every outgoing chart-repo HTTP request gets a client span
// linked to the caller's trace.
func (g *redirectSafeHTTPGetter) sharedTransport() http.RoundTripper {
	g.once.Do(func() {
		g.transport = otelhttp.NewTransport(&http.Transport{
			DisableCompression: true,
			Proxy:              http.ProxyFromEnvironment,
			TLSClientConfig:    &tls.Config{},
		})
	})
	return g.transport
}
