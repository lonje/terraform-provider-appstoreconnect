package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

func TestRetryPolicy_429_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: 429}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on 429")
	}
}

func TestRetryPolicy_401_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusUnauthorized}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on a transient 401")
	}
}

func TestRetryPolicy_500_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: 500}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on 500")
	}
}

func TestRetryPolicy_502_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: 502}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on 502")
	}
}

func TestRetryPolicy_501_DoesNotRetry(t *testing.T) {
	resp := &http.Response{StatusCode: 501}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if retry {
		t.Error("expected no retry on 501")
	}
}

func TestRetryPolicy_200_DoesNotRetry(t *testing.T) {
	resp := &http.Response{StatusCode: 200}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if retry {
		t.Error("expected no retry on 200")
	}
}

func TestRetryPolicy_404_DoesNotRetry(t *testing.T) {
	resp := &http.Response{StatusCode: 404}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if retry {
		t.Error("expected no retry on 404")
	}
}

func TestRetryPolicy_ConnectionError_Retries(t *testing.T) {
	retry, err := retryPolicy(context.Background(), nil, io.ErrUnexpectedEOF)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on connection error")
	}
}

func TestRetryPolicy_CancelledContext_DoesNotRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	retry, err := retryPolicy(ctx, nil, nil)
	if err == nil {
		t.Fatal("expected context error")
	}
	if retry {
		t.Error("expected no retry on cancelled context")
	}
}

func TestRetryPolicy_PostNeverRetries(t *testing.T) {
	ctx := context.WithValue(context.Background(), requestMethodKey{}, http.MethodPost)
	for name, tc := range map[string]struct {
		resp *http.Response
		err  error
	}{
		"server error":    {resp: &http.Response{StatusCode: 500}},
		"rate limited":    {resp: &http.Response{StatusCode: 429}},
		"unauthorized":    {resp: &http.Response{StatusCode: http.StatusUnauthorized}},
		"transport error": {err: io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			retry, err := retryPolicy(ctx, tc.resp, tc.err)
			if err != nil || retry {
				t.Fatalf("expected POST to never retry, got retry=%v err=%v", retry, err)
			}
		})
	}
}

func TestRetryableClient_BoundsEachAttempt(t *testing.T) {
	tagging, ok := newRetryableClient(&countingTokens{}).Transport.(methodTaggingTransport)
	if !ok {
		t.Fatalf("expected the method tagging transport, got %T", newRetryableClient(&countingTokens{}).Transport)
	}
	transport, ok := tagging.next.(*retryablehttp.RoundTripper)
	if !ok {
		t.Fatalf("expected the retryable round tripper, got %T", tagging.next)
	}
	if got := transport.Client.HTTPClient.Timeout; got != requestAttemptTimeout {
		t.Fatalf("expected a %s per-attempt timeout, got %s", requestAttemptTimeout, got)
	}
}

type countingTokens struct {
	mu    sync.Mutex
	count int
}

func (c *countingTokens) Token() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.count++
	return fmt.Sprintf("token-%d", c.count), nil
}

type recordedRequest struct {
	method        string
	authorization string
}

func newRetryingTestClient(t *testing.T, handler func(attempt int, w http.ResponseWriter)) (*apiClient, func() []recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, recordedRequest{method: r.Method, authorization: r.Header.Get("Authorization")})
		attempt := len(seen)
		mu.Unlock()
		handler(attempt, w)
	}))
	t.Cleanup(server.Close)
	tokens := &countingTokens{}
	return newAPIClient(server.URL, newRetryableClient(tokens), tokens), func() []recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedRequest(nil), seen...)
	}
}

func unavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "0")
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{"errors": []apiErrorDetail{{
		Status: "503",
		Code:   "SERVICE_UNAVAILABLE",
		Title:  "The service is temporarily unavailable.",
	}}})
}

func TestRetryableClient_DoesNotRetryPost(t *testing.T) {
	client, requests := newRetryingTestClient(t, func(_ int, w http.ResponseWriter) { unavailable(w) })

	err := client.post(t.Context(), "/v1/items", map[string]string{"name": "Example"}, nil)
	if !hasStatus(err, http.StatusServiceUnavailable) {
		t.Fatalf("expected the 503 to surface as an apiError, got %v", err)
	}
	if got := len(requests()); got != 1 {
		t.Fatalf("expected exactly one POST attempt, got %d", got)
	}
}

func TestRetryableClient_RetriesIdempotentMethodsWithFreshTokens(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			client, requests := newRetryingTestClient(t, func(attempt int, w http.ResponseWriter) {
				if attempt == 1 {
					unavailable(w)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})

			if err := client.send(t.Context(), method, client.endpoint("/v1/items/ITEM", nil), nil, nil); err != nil {
				t.Fatalf("expected the retry to succeed, got %v", err)
			}
			seen := requests()
			if len(seen) != 2 {
				t.Fatalf("expected a retry, got %d attempts", len(seen))
			}
			if seen[0].authorization == seen[1].authorization {
				t.Fatalf("expected each attempt to ask the token source again, both used %q", seen[0].authorization)
			}
		})
	}
}

func TestRetryableClient_RetriesTransientUnauthorized(t *testing.T) {
	client, requests := newRetryingTestClient(t, func(attempt int, w http.ResponseWriter) {
		if attempt == 1 {
			writeError(w, http.StatusUnauthorized, "NOT_AUTHORIZED", "Provide a properly configured and signed bearer token, and make sure that it has not expired.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	if err := client.send(t.Context(), http.MethodGet, client.endpoint("/v1/items/ITEM", nil), nil, nil); err != nil {
		t.Fatalf("expected the retry after a transient 401 to succeed, got %v", err)
	}
	if seen := requests(); len(seen) != 2 {
		t.Fatalf("expected a retry, got %d attempts", len(seen))
	}
}

func TestRetryableClient_ExhaustedRetriesKeepAppleErrors(t *testing.T) {
	client, requests := newRetryingTestClient(t, func(_ int, w http.ResponseWriter) { unavailable(w) })

	err := client.get(t.Context(), "/v1/items", nil, nil)
	var apiErr *apiError
	if !errors.As(err, &apiErr) || len(apiErr.Errors) != 1 || apiErr.Errors[0].Code != "SERVICE_UNAVAILABLE" {
		t.Fatalf("expected the final response to decode into an apiError, got %v", err)
	}
	if got := len(requests()); got != 6 {
		t.Fatalf("expected the initial attempt plus 5 retries, got %d", got)
	}
}

type fakeCreated struct{ id string }

// createAttempts plays a create that fails with the given errors in turn and
// then succeeds, and a lookup that finds the object from the given attempt on
// (0 for never).
type createAttempts struct {
	failures []error
	storedAt int
	creates  int
	lookups  int
}

func (c *createAttempts) create() (*fakeCreated, error) {
	c.creates++
	if c.creates <= len(c.failures) {
		return nil, c.failures[c.creates-1]
	}
	return &fakeCreated{id: "created"}, nil
}

func (c *createAttempts) lookup() (*fakeCreated, error) {
	c.lookups++
	if c.storedAt != 0 && c.creates >= c.storedAt {
		return &fakeCreated{id: "adopted"}, nil
	}
	return nil, nil
}

func noCreateRetryWaits(t *testing.T) {
	t.Helper()
	saved := createRetryDelays
	createRetryDelays = []time.Duration{0, 0, 0}
	t.Cleanup(func() { createRetryDelays = saved })
}

func TestCreateWithRetry(t *testing.T) {
	serverError := &apiError{StatusCode: http.StatusInternalServerError}
	for name, tc := range map[string]struct {
		attempts    createAttempts
		wantID      string
		wantErr     int
		wantCreates int
		wantLookups int
	}{
		"succeeds at once":                   {wantID: "created", wantCreates: 1},
		"server error not stored is retried": {attempts: createAttempts{failures: []error{serverError}}, wantID: "created", wantCreates: 2, wantLookups: 1},
		"server error stored is adopted":     {attempts: createAttempts{failures: []error{serverError}, storedAt: 1}, wantID: "adopted", wantCreates: 1, wantLookups: 1},
		"rate limit is retried":              {attempts: createAttempts{failures: []error{&apiError{StatusCode: http.StatusTooManyRequests}}}, wantID: "created", wantCreates: 2, wantLookups: 1},
		"transient 401 is retried":           {attempts: createAttempts{failures: []error{&apiError{StatusCode: http.StatusUnauthorized}}}, wantID: "created", wantCreates: 2, wantLookups: 1},
		"network error is retried":           {attempts: createAttempts{failures: []error{io.ErrUnexpectedEOF}}, wantID: "created", wantCreates: 2, wantLookups: 1},
		"bad request is not retried":         {attempts: createAttempts{failures: []error{&apiError{StatusCode: http.StatusBadRequest}}}, wantErr: http.StatusBadRequest, wantCreates: 1},
		"conflict is not retried":            {attempts: createAttempts{failures: []error{&apiError{StatusCode: http.StatusConflict}}}, wantErr: http.StatusConflict, wantCreates: 1},
		"gives up after four attempts": {
			attempts:    createAttempts{failures: []error{serverError, serverError, serverError, serverError, serverError}},
			wantErr:     http.StatusInternalServerError,
			wantCreates: 4,
			wantLookups: 4,
		},
	} {
		t.Run(name, func(t *testing.T) {
			noCreateRetryWaits(t)
			attempts := tc.attempts
			got, err := createWithRetry(t.Context(), attempts.create, attempts.lookup)
			switch {
			case tc.wantErr != 0 && !hasStatus(err, tc.wantErr):
				t.Fatalf("expected HTTP %d, got %v", tc.wantErr, err)
			case tc.wantErr == 0 && (err != nil || got == nil || got.id != tc.wantID):
				t.Fatalf("expected %q, got %+v, %v", tc.wantID, got, err)
			}
			if attempts.creates != tc.wantCreates || attempts.lookups != tc.wantLookups {
				t.Fatalf("expected %d creates and %d lookups, got %d and %d", tc.wantCreates, tc.wantLookups, attempts.creates, attempts.lookups)
			}
		})
	}
}

func TestCreateWithRetry_LookupFailureStopsRetries(t *testing.T) {
	noCreateRetryWaits(t)
	creates := 0
	_, err := createWithRetry(t.Context(),
		func() (*fakeCreated, error) {
			creates++
			return nil, &apiError{StatusCode: http.StatusInternalServerError}
		},
		func() (*fakeCreated, error) { return nil, &apiError{StatusCode: http.StatusServiceUnavailable} })
	if !hasStatus(err, http.StatusInternalServerError) {
		t.Fatalf("expected the create's error, got %v", err)
	}
	if creates != 1 {
		t.Fatalf("expected no new create while it is unknown whether the object exists, got %d creates", creates)
	}
}

func TestCreateWithRetry_StopsWhenContextIsCancelled(t *testing.T) {
	saved := createRetryDelays
	createRetryDelays = []time.Duration{time.Hour, time.Hour, time.Hour}
	t.Cleanup(func() { createRetryDelays = saved })

	ctx, cancel := context.WithCancel(t.Context())
	creates := 0
	done := make(chan error, 1)
	go func() {
		_, err := createWithRetry(ctx,
			func() (*fakeCreated, error) {
				creates++
				return nil, &apiError{StatusCode: http.StatusInternalServerError}
			},
			func() (*fakeCreated, error) {
				cancel()
				return nil, nil
			})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !hasStatus(err, http.StatusInternalServerError) {
			t.Fatalf("expected the create's error joined with the cancellation, got %v", err)
		}
		if creates != 1 {
			t.Fatalf("expected no create after the cancellation, got %d creates", creates)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the retry kept waiting after the context was cancelled")
	}
}

func TestCreateRetryDelay(t *testing.T) {
	for range 100 {
		if d := createRetryDelay(2*time.Second, &apiError{StatusCode: http.StatusInternalServerError}); d < 2*time.Second || d > 3*time.Second {
			t.Fatalf("expected 2s plus up to 1s of jitter, got %s", d)
		}
	}
	if d := createRetryDelay(time.Second, &apiError{StatusCode: http.StatusTooManyRequests, RetryAfter: 7 * time.Second}); d != 7*time.Second {
		t.Fatalf("expected the Retry-After of 7s, got %s", d)
	}
	if d := createRetryDelay(time.Second, &apiError{StatusCode: http.StatusTooManyRequests, RetryAfter: time.Hour}); d != maxRetryAfter {
		t.Fatalf("expected Retry-After to be capped at %s, got %s", maxRetryAfter, d)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for header, want := range map[string]time.Duration{
		"":                              0,
		"5":                             5 * time.Second,
		"0":                             0,
		"-3":                            0,
		"soon":                          0,
		"Tue, 15 Dec 2026 12:00:30 GMT": 30 * time.Second,
		"Tue, 15 Dec 2026 11:59:00 GMT": 0,
	} {
		if got := retryAfter(header, now); got != want {
			t.Errorf("retryAfter(%q) = %s, want %s", header, got, want)
		}
	}
}

func TestDecodeAPIError_KeepsRetryAfter(t *testing.T) {
	client, _ := newRetryingTestClient(t, func(_ int, w http.ResponseWriter) {
		w.Header().Set("Retry-After", "3")
		writeError(w, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "slow down")
	})
	err := client.post(t.Context(), "/v1/items", map[string]string{"name": "Example"}, nil)
	var apiErr *apiError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 3*time.Second {
		t.Fatalf("expected the error to carry the 3s Retry-After, got %v", err)
	}
}
