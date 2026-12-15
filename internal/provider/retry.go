package provider

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

const requestAttemptTimeout = 90 * time.Second

type requestMethodKey struct{}

type methodTaggingTransport struct {
	next http.RoundTripper
}

func (t methodTaggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.next.RoundTrip(req.WithContext(context.WithValue(req.Context(), requestMethodKey{}, req.Method)))
}

func newRetryableClient(tokens bearerTokenSource) *http.Client {
	client := retryablehttp.NewClient()
	client.HTTPClient.Timeout = requestAttemptTimeout
	client.RetryMax = 5
	client.CheckRetry = retryPolicy
	client.ErrorHandler = retryablehttp.PassthroughErrorHandler
	client.PrepareRetry = func(req *http.Request) error {
		token, err := tokens.Token()
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
	client.Logger = nil
	return &http.Client{Transport: methodTaggingTransport{next: &retryablehttp.RoundTripper{Client: client}}}
}

func retryPolicy(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if method, _ := ctx.Value(requestMethodKey{}).(string); method == http.MethodPost {
		return false, nil
	}
	if err != nil {
		return true, nil
	}
	if resp.StatusCode == 429 {
		return true, nil
	}
	// App Store Connect now and then answers a valid token with 401
	// NOT_AUTHORIZED when many requests run at once, and accepts the same
	// request a moment later. A retry signs a fresh token (PrepareRetry), and a
	// token that is really wrong still fails after the last attempt.
	if resp.StatusCode == http.StatusUnauthorized {
		return true, nil
	}
	if resp.StatusCode >= 500 && resp.StatusCode != 501 {
		return true, nil
	}
	return false, nil
}

// createRetryDelays are the waits before the second, third and fourth attempt
// of a create that failed in a way that may pass on its own.
var createRetryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// maxRetryAfter caps how long a Retry-After header can make a create wait.
const maxRetryAfter = time.Minute

// createWithRetry runs a create, which the client never retries, and retries
// it when it fails with a server error, a rate limit or a network error.
// Before each new attempt it calls lookup, which finds the object the create
// was making, and returns that object if the failed attempt stored it after
// all, so an object is never created twice. When the lookup fails too, the
// create is not retried, since whether the object exists is not known. Any
// other failure is returned at once.
func createWithRetry[T any](ctx context.Context, create, lookup func() (*T, error)) (*T, error) {
	for attempt := 0; ; attempt++ {
		created, err := create()
		if err == nil || !createRetryable(err) {
			return created, err
		}
		if found, lookupErr := lookup(); lookupErr != nil {
			return nil, err
		} else if found != nil {
			return found, nil
		}
		if attempt == len(createRetryDelays) {
			return nil, err
		}
		timer := time.NewTimer(createRetryDelay(createRetryDelays[attempt], err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errors.Join(err, ctx.Err())
		case <-timer.C:
		}
	}
}

// createRetryable tells whether a failed create may pass when tried again: a
// server error or a network error, whose outcome is unknown, a rate limit, or
// a 401. App Store Connect answers a few of many parallel requests with a 401
// NOT_AUTHORIZED for a valid token (seen on creates under Terraform's default
// parallelism); such a request was not carried out, and each attempt signs a
// fresh token.
func createRetryable(err error) bool {
	return createOutcomeUnknown(err) ||
		hasStatus(err, http.StatusTooManyRequests) ||
		hasStatus(err, http.StatusUnauthorized)
}

// createRetryDelay is the wait the response asked for in Retry-After, up to
// maxRetryAfter, or else base with up to half of it added at random, so that
// parallel creates do not retry in step.
func createRetryDelay(base time.Duration, err error) time.Duration {
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		return min(apiErr.RetryAfter, maxRetryAfter)
	}
	if base <= 0 {
		return 0
	}
	return base + rand.N(base/2+1)
}

// assetUploadTimeout bounds one attempt of an asset upload request.
const assetUploadTimeout = 5 * time.Minute

// assetUploadClient sends the parts of images and other assets to the URLs
// App Store Connect's upload operations name. Each part is a PUT of a fixed
// byte range, which may be sent again, so it is retried on network errors, 429
// and 5xx except 501, honoring Retry-After. It sets no Authorization header:
// those URLs are not the API's.
var assetUploadClient = newAssetUploadClient()

func newAssetUploadClient() *http.Client {
	client := retryablehttp.NewClient()
	client.HTTPClient.Timeout = assetUploadTimeout
	client.RetryMax = 5
	client.CheckRetry = retryablehttp.DefaultRetryPolicy
	client.ErrorHandler = retryablehttp.PassthroughErrorHandler
	client.Logger = nil
	return &http.Client{Transport: &retryablehttp.RoundTripper{Client: client}}
}
