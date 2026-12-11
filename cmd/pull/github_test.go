package pull

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/majikmate/gh-mmc/pkg/ghapi"
)

// fakeGitHub answers the requests of a REST client with the responses by method and path, and records the requests
type fakeGitHub struct {
	mu        sync.Mutex
	responses map[string]fakeResponse
	requests  []string
}

type fakeResponse struct {
	status int
	body   string
}

func (f *fakeGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	key := req.Method + " " + strings.TrimPrefix(req.URL.Path, "/")
	f.mu.Lock()
	f.requests = append(f.requests, key)
	r, ok := f.responses[key]
	f.mu.Unlock()
	if !ok {
		r = fakeResponse{http.StatusNotFound, `{"message": "Not Found"}`}
	}
	return &http.Response{
		StatusCode: r.status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Request:    req,
	}, nil
}

func newFakeClient(t *testing.T, responses map[string]fakeResponse) (*api.RESTClient, *fakeGitHub) {
	t.Helper()
	fake := &fakeGitHub{responses: responses}
	client, err := api.NewRESTClient(api.ClientOptions{Host: "github.com", AuthToken: "token", Transport: fake})
	if err != nil {
		t.Fatal(err)
	}
	return client, fake
}

func TestFindStudentRepository(t *testing.T) {
	const path = "GET repos/org/class-course-student"
	tests := []struct {
		name     string
		response fakeResponse
		want     string
		wantErr  bool
	}{
		{"exists", fakeResponse{200, `{"name": "class-course-student", "full_name": "org/class-course-student"}`}, "org/class-course-student", false},
		{"exists with other case", fakeResponse{200, `{"name": "Class-Course-Student", "full_name": "Org/Class-Course-Student"}`}, "Org/Class-Course-Student", false},
		{"does not exist", fakeResponse{404, `{"message": "Not Found"}`}, "", false},
		{"renamed", fakeResponse{200, `{"name": "other", "full_name": "org/other"}`}, "", false},
		{"transferred", fakeResponse{200, `{"name": "class-course-student", "full_name": "other/class-course-student"}`}, "", false},
		{"fails", fakeResponse{500, `{"message": "Server Error"}`}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := newFakeClient(t, map[string]fakeResponse{path: tt.response})
			repository, err := findStudentRepository(client, "org", &student{repoName: "class-course-student"})
			if (err != nil) != tt.wantErr {
				t.Fatalf("findStudentRepository() error = %v, want error %v", err, tt.wantErr)
			}
			if repository.FullName != tt.want {
				t.Fatalf("findStudentRepository() = %q, want %q", repository.FullName, tt.want)
			}
		})
	}
}

func TestEnableWorkflows(t *testing.T) {
	const repo = "repos/org/repo"
	tests := []struct {
		name        string
		workflows   string
		actions     string
		wantEnabled []string
		want        bool
	}{
		{"all active", `[{"id": 1, "state": "active"}, {"id": 2, "state": "active"}]`, `{"enabled": true}`, nil, false},
		{"all active, Actions disabled", `[{"id": 1, "state": "active"}]`, `{"enabled": false}`, nil, true},
		{"some disabled", `[{"id": 1, "state": "active"}, {"id": 2, "state": "disabled_manually"}, {"id": 3, "state": "disabled_fork"}, {"id": 4, "state": "deleted"}]`, `{"enabled": true}`, []string{"2", "3"}, true},
		{"no workflows yet", `[]`, `{"enabled": true}`, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			responses := map[string]fakeResponse{
				"GET " + repo + "/actions/workflows":   {200, `{"workflows": ` + tt.workflows + `}`},
				"GET " + repo + "/actions/permissions": {200, tt.actions},
				"PUT " + repo + "/actions/permissions": {204, ``},
			}
			for _, id := range []string{"1", "2", "3", "4"} {
				responses["PUT "+repo+"/actions/workflows/"+id+"/enable"] = fakeResponse{204, ``}
			}
			client, fake := newFakeClient(t, responses)

			enabled, err := enableWorkflows(client, ghapi.GithubRepository{FullName: "org/repo"})
			if err != nil {
				t.Fatalf("enableWorkflows() error = %v", err)
			}
			if enabled != tt.want {
				t.Fatalf("enableWorkflows() = %v, want %v", enabled, tt.want)
			}

			got := []string{}
			actionsEnabled := false
			for _, r := range fake.requests {
				if id, ok := strings.CutPrefix(r, "PUT "+repo+"/actions/workflows/"); ok {
					got = append(got, strings.TrimSuffix(id, "/enable"))
				}
				actionsEnabled = actionsEnabled || r == "PUT "+repo+"/actions/permissions"
			}
			if strings.Join(got, ",") != strings.Join(tt.wantEnabled, ",") {
				t.Fatalf("enabled workflows %v, want %v", got, tt.wantEnabled)
			}
			if !actionsEnabled {
				t.Fatal("GitHub Actions was not enabled, want it enabled on every run")
			}
		})
	}
}
