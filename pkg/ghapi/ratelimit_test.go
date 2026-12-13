package ghapi

import (
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

func TestRateLimitWait(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	reset := strconv.FormatInt(now.Add(30*time.Second).Unix(), 10)
	tests := []struct {
		name     string
		err      error
		wantWait time.Duration
		want     bool
	}{
		{"no error", nil, 0, false},
		{"other error", errors.New("connection reset"), 0, false},
		{"not found", &api.HTTPError{StatusCode: http.StatusNotFound}, 0, false},
		{"forbidden", &api.HTTPError{StatusCode: http.StatusForbidden, Message: "Resource not accessible"}, 0, false},
		{"too many requests", &api.HTTPError{StatusCode: http.StatusTooManyRequests}, time.Minute, true},
		{"too many requests, retry after", &api.HTTPError{StatusCode: http.StatusTooManyRequests, Headers: http.Header{"Retry-After": {"5"}}}, 5 * time.Second, true},
		{"secondary rate limit", &api.HTTPError{StatusCode: http.StatusForbidden, Message: "You have exceeded a secondary rate limit"}, time.Minute, true},
		{"primary rate limit", &api.HTTPError{StatusCode: http.StatusForbidden, Headers: http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {reset}}}, 30 * time.Second, true},
		{"primary rate limit, reset passed", &api.HTTPError{StatusCode: http.StatusTooManyRequests, Headers: http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"1"}}}, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wait, limited := RateLimitWait(tt.err, now)
			if limited != tt.want || wait != tt.wantWait {
				t.Fatalf("RateLimitWait() = %v, %v, want %v, %v", wait, limited, tt.wantWait, tt.want)
			}
		})
	}
}
