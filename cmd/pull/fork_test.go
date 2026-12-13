package pull

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/majikmate/gh-mmc/pkg/ghapi"
)

// forkingGitHub answers fork requests like GitHub, refusing the first refusals of them with 429 Too Many Requests, and
// records how many forks are created at the same time
type forkingGitHub struct {
	refusals   atomic.Int32
	retryAfter string
	running    atomic.Int32
	most       atomic.Int32
	mu         sync.Mutex
	forks      []string
}

func (f *forkingGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	now := f.running.Add(1)
	defer f.running.Add(-1)
	for m := f.most.Load(); now > m && !f.most.CompareAndSwap(m, now); m = f.most.Load() {
	}
	time.Sleep(5 * time.Millisecond)

	respond := func(status int, header http.Header, body string) (*http.Response, error) {
		header.Set("Content-Type", "application/json")
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}
	if f.refusals.Add(-1) >= 0 {
		header := http.Header{}
		if f.retryAfter != "" {
			header.Set("Retry-After", f.retryAfter)
		}
		return respond(http.StatusTooManyRequests, header, `{"message": "Too Many Requests"}`)
	}

	body, _ := io.ReadAll(req.Body)
	name := strings.Split(strings.Split(string(body), `"name":"`)[1], `"`)[0]
	f.mu.Lock()
	f.forks = append(f.forks, name)
	f.mu.Unlock()
	return respond(http.StatusAccepted, http.Header{}, fmt.Sprintf(`{"name": "%s", "full_name": "org/%s"}`, name, name))
}

func forkingClient(t *testing.T, f *forkingGitHub) *api.RESTClient {
	t.Helper()
	client, err := api.NewRESTClient(api.ClientOptions{Host: "github.com", AuthToken: "token", Transport: f})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// recordSleeps replaces sleep for the test and returns the durations slept
func recordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	var mu sync.Mutex
	slept := []time.Duration{}
	sleep = func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		slept = append(slept, d)
	}
	t.Cleanup(func() { sleep = time.Sleep })
	return &slept
}

func TestCreateForkOneAtATime(t *testing.T) {
	recordSleeps(t)
	f := &forkingGitHub{}
	client := forkingClient(t, f)
	starter := ghapi.GithubRepository{FullName: "org/class-course"}

	const n = 13
	runInOrder(n, n, func(i int) string {
		name := fmt.Sprintf("class-course-student%d", i)
		fork, err := createFork(client, starter, "org", name)
		if err != nil || fork.Name != name {
			t.Errorf("createFork(%s) = %q, %v", name, fork.Name, err)
		}
		return name
	}, func(string) {})

	if len(f.forks) != n {
		t.Fatalf("created %d forks, want %d", len(f.forks), n)
	}
	if m := f.most.Load(); m != 1 {
		t.Fatalf("%d forks were created at the same time, want one at a time", m)
	}
}

func TestCreateForkWaitsForTheRateLimit(t *testing.T) {
	tests := []struct {
		name       string
		refusals   int32
		retryAfter string
		wantSleeps []time.Duration
		wantErr    bool
	}{
		{"no refusal", 0, "", []time.Duration{}, false},
		{"refused once, retry after", 1, "7", []time.Duration{7 * time.Second}, false},
		{"refused twice, without retry after", 2, "", []time.Duration{time.Minute, time.Minute}, false},
		{"refused every time", maxForkAttempts, "1", []time.Duration{time.Second, time.Second}, true},
		{"asked to wait too long", 1, "3600", []time.Duration{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slept := recordSleeps(t)
			f := &forkingGitHub{retryAfter: tt.retryAfter}
			f.refusals.Store(tt.refusals)

			fork, err := createFork(forkingClient(t, f), ghapi.GithubRepository{FullName: "org/class-course"}, "org", "class-course-student")
			if (err != nil) != tt.wantErr {
				t.Fatalf("createFork() error = %v, want error %v", err, tt.wantErr)
			}
			if !tt.wantErr && fork.Name != "class-course-student" {
				t.Fatalf("createFork() = %q, want the fork", fork.Name)
			}
			if fmt.Sprint(*slept) != fmt.Sprint(tt.wantSleeps) {
				t.Fatalf("slept %v, want %v", *slept, tt.wantSleeps)
			}
		})
	}
}
