package request

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"time"
)

type Request struct {
	client    *http.Client
	userAgent string
}

var transport = func() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 15 * time.Second}
	}

	transport := base.Clone()
	transport.ResponseHeaderTimeout = 15 * time.Second

	return transport
}()

func New(userAgent string) Request {
	return Request{
		client:    &http.Client{Transport: transport},
		userAgent: userAgent,
	}
}

func (r Request) Do(ctx context.Context, requestURL string) (*http.Response, error) {
	if err := validateURL(requestURL); err != nil {
		return nil, err
	}

	delay := time.Second

	for {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("request to %s aborted: %w", requestURL, ctx.Err())
		}

		response, err := r.attemptRequest(ctx, requestURL)
		if err != nil || response == nil {
			log.Printf("request to %s failed with error %v. Will retry in %v", requestURL, err, delay)

			if err := waitRetry(ctx, delay); err != nil {
				return nil, err
			}

			delay = nextDelay(delay)

			continue
		}

		if response.StatusCode < http.StatusBadRequest {
			return response, nil
		}

		response.Body.Close()

		if retryableStatus(response.StatusCode) {
			log.Printf("request to %s failed with status code %d. Will retry in %v", requestURL, response.StatusCode, delay)

			if err := waitRetry(ctx, delay); err != nil {
				return nil, err
			}

			delay = nextDelay(delay)

			continue
		}

		return nil, fmt.Errorf("request to %s failed with status code %d", requestURL, response.StatusCode)
	}
}

func validateURL(requestURL string) error {
	parsedURL, err := url.ParseRequestURI(requestURL)
	if err != nil {
		return fmt.Errorf("invalid request URL %q: %w", requestURL, err)
	}

	if parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return fmt.Errorf("unsupported request URL %q", requestURL)
	}

	return nil
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= http.StatusInternalServerError
}

func nextDelay(delay time.Duration) time.Duration {
	return min(delay*2, 30*time.Second)
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("retry cancelled: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

func (r Request) ResolveReference(uri string, referenceURL *url.URL) (*url.URL, error) {
	parsedURI, err := url.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("cannot parse segment uri %s: %w", uri, err)
	}

	return referenceURL.ResolveReference(parsedURI), nil
}

func (r Request) attemptRequest(context context.Context, requestURL string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(context, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}

	request.Header.Add("User-Agent", r.userAgent)

	response, err := r.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}

	return response, nil
}
