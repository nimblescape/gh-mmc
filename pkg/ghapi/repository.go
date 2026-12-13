package ghapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/auth"
	"github.com/nimblescape/prompt"
)

type GitHubUser struct {
	Id    int    `json:"id"`
	Login string `json:"login"`
}

type GitHubCollaborator struct {
	Login       string `json:"login"`
	Permissions struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

type GitHubInvitation struct {
	Invitee     GitHubUser `json:"invitee"`
	Permissions string     `json:"permissions"`
}

// getAllPages fetches all pages of a list endpoint
func getAllPages[T any](client *api.RESTClient, path string) ([]T, error) {
	var allItems []T
	perPage := 100

	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}

	for page := 1; ; page++ {
		var items []T
		err := client.Get(fmt.Sprintf("%s%spage=%v&per_page=%v", path, separator, page, perPage), &items)
		if err != nil {
			return nil, err
		}

		allItems = append(allItems, items...)

		// If we got fewer items than the page size, we've reached the end
		if len(items) < perPage {
			return allItems, nil
		}
	}
}

// GetCurrentUser returns the logged in user
func GetCurrentUser(client *api.RESTClient) (GitHubUser, error) {
	var response GitHubUser

	err := client.Get("user", &response)
	if err != nil {
		return GitHubUser{}, err
	}

	return response, nil
}

// ListAllOrganizationRepositories returns all repositories of an organization the current user has access to
func ListAllOrganizationRepositories(client *api.RESTClient, orgName string) ([]GithubRepository, error) {
	return getAllPages[GithubRepository](client, fmt.Sprintf("orgs/%s/repos?type=all", orgName))
}

// IsPrivate checks if the repository is private, i.e. neither public nor internal
func (r GithubRepository) IsPrivate() bool {
	if r.Visibility != "" {
		return r.Visibility == "private"
	}
	return r.Private
}

// SetRepositoryPrivate changes the visibility of the repository to private
func SetRepositoryPrivate(client *api.RESTClient, repository GithubRepository) (GithubRepository, error) {
	body, err := json.Marshal(map[string]any{
		"visibility": "private",
	})
	if err != nil {
		return GithubRepository{}, err
	}

	var response GithubRepository
	err = client.Patch(fmt.Sprintf("repos/%s", repository.FullName), bytes.NewReader(body), &response)
	if err != nil {
		return GithubRepository{}, err
	}

	return response, nil
}

// MergeUpstream synchronizes the branch of the forked repository with its upstream repository. It returns how the
// changes were merged, i.e. fast-forward or merge, or none if the branch was up to date already.
func MergeUpstream(client *api.RESTClient, repository GithubRepository, branch string) (string, error) {
	body, err := json.Marshal(map[string]any{
		"branch": branch,
	})
	if err != nil {
		return "", err
	}

	var response struct {
		MergeType string `json:"merge_type"`
	}
	err = client.Post(fmt.Sprintf("repos/%s/merge-upstream", repository.FullName), bytes.NewReader(body), &response)
	if err != nil {
		var httpErr *api.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict {
			return "", errors.New("the branch has merge conflicts with the upstream repository, merge it manually")
		}
		return "", err
	}

	return response.MergeType, nil
}

// DeleteRepository deletes the repository, which requires the delete_repo scope. A deleted repository cannot be
// restored if it is part of a fork network.
func DeleteRepository(client *api.RESTClient, repository GithubRepository) error {
	return client.Delete(fmt.Sprintf("repos/%s", repository.FullName), nil)
}

// ListForks returns all forks of the repository
func ListForks(client *api.RESTClient, repository GithubRepository) ([]GithubRepository, error) {
	return getAllPages[GithubRepository](client, fmt.Sprintf("repos/%s/forks", repository.FullName))
}

// defaultRateLimitWait is the time to wait after GitHub refused a request for a secondary rate limit without saying
// how long to wait. GitHub asks to wait at least one minute then.
const defaultRateLimitWait = time.Minute

// RateLimitWait checks if the error is a response of the GitHub API that refused the request for a rate limit, i.e.
// 429 Too Many Requests, or 403 Forbidden for a rate limit, and returns how long to wait before trying again, as
// GitHub asks for it: the seconds of the retry-after header, else until the time of the x-ratelimit-reset header if
// no request is remaining, else one minute.
func RateLimitWait(err error, now time.Time) (time.Duration, bool) {
	var httpErr *api.HTTPError
	if !errors.As(err, &httpErr) {
		return 0, false
	}
	remaining := httpErr.Headers.Get("X-RateLimit-Remaining")
	limited := httpErr.StatusCode == http.StatusTooManyRequests ||
		httpErr.StatusCode == http.StatusForbidden && (remaining == "0" || strings.Contains(strings.ToLower(httpErr.Message), "rate limit"))
	if !limited {
		return 0, false
	}

	if seconds, err := strconv.Atoi(httpErr.Headers.Get("Retry-After")); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second, true
	}
	if reset, err := strconv.ParseInt(httpErr.Headers.Get("X-RateLimit-Reset"), 10, 64); err == nil && remaining == "0" {
		if wait := time.Unix(reset, 0).Sub(now); wait > 0 {
			return wait, true
		}
		return 0, true
	}
	return defaultRateLimitWait, true
}

// IsNotFound checks if the error is a Not Found response of the GitHub API
func IsNotFound(err error) bool {
	var httpErr *api.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound
}

// RepositoryURL returns the URL of the repository with the full name, i.e. owner/name, on the default GitHub host
func RepositoryURL(fullName string) string {
	host, _ := auth.DefaultHost()
	return fmt.Sprintf("https://%s/%s", host, fullName)
}

// FullNameFromURL returns the full name, i.e. owner/name, of the repository with the URL
func FullNameFromURL(repositoryURL string) (string, error) {
	u, err := url.Parse(repositoryURL)
	if err != nil {
		return "", fmt.Errorf("invalid repository URL %q: %v", repositoryURL, err)
	}

	parts := strings.Split(strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/"), "/")
	if u.Host == "" || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("invalid repository URL %q", repositoryURL)
	}

	return parts[0] + "/" + parts[1], nil
}

// GetRepository returns a repository by its full name, i.e. owner/name
func GetRepository(client *api.RESTClient, fullName string) (GithubRepository, error) {
	var response GithubRepository

	err := client.Get(fmt.Sprintf("repos/%s", fullName), &response)
	if err != nil {
		return GithubRepository{}, err
	}

	return response, nil
}

// ListUsersWithWriteAccess returns the logins of all users that were granted at least write access to the
// repository directly, either as collaborator or by a pending invitation. Access by organization ownership or
// by teams is not included.
func ListUsersWithWriteAccess(client *api.RESTClient, repository GithubRepository) ([]string, error) {
	// The collaborators and the invitations are requested at the same time
	var (
		collaborators                    []GitHubCollaborator
		invitations                      []GitHubInvitation
		collaboratorsErr, invitationsErr error
		wg                               sync.WaitGroup
	)
	wg.Go(func() {
		collaborators, collaboratorsErr = getAllPages[GitHubCollaborator](client, fmt.Sprintf("repos/%s/collaborators?affiliation=direct", repository.FullName))
	})
	wg.Go(func() {
		invitations, invitationsErr = getAllPages[GitHubInvitation](client, fmt.Sprintf("repos/%s/invitations", repository.FullName))
	})
	wg.Wait()
	if collaboratorsErr != nil {
		return nil, collaboratorsErr
	}
	if invitationsErr != nil {
		return nil, invitationsErr
	}

	logins := make([]string, 0)
	for _, collaborator := range collaborators {
		if collaborator.Permissions.Push {
			logins = append(logins, collaborator.Login)
		}
	}
	for _, invitation := range invitations {
		switch invitation.Permissions {
		case "write", "maintain", "admin":
			logins = append(logins, invitation.Invitee.Login)
		}
	}

	return logins, nil
}

// AddCollaborator grants the user the permission (pull, triage, push, maintain or admin) to the repository
func AddCollaborator(client *api.RESTClient, repository GithubRepository, username string, permission string) error {
	body, err := json.Marshal(map[string]any{
		"permission": permission,
	})
	if err != nil {
		return err
	}

	return client.Put(fmt.Sprintf("repos/%s/collaborators/%s", repository.FullName, username), bytes.NewReader(body), nil)
}

// maxSearchResults is the maximum number of results the search API returns for a query
const maxSearchResults = 1000

// ListTemplateRepositories returns all template repositories in the organizations with the logins that are not
// archived. The repositories are searched, since the endpoints listing the repositories of an organization cannot
// filter template repositories. Forks are included, since the search excludes them by default. Organizations that do
// not exist or cannot be accessed are ignored by the search.
func ListTemplateRepositories(client *api.RESTClient, organizations []string) ([]GithubRepository, error) {
	qualifiers := []string{"template:true", "archived:false", "fork:true"}
	for _, org := range organizations {
		qualifiers = append(qualifiers, "org:"+org)
	}
	query := url.QueryEscape(strings.Join(qualifiers, " "))

	perPage := 100
	templates := make([]GithubRepository, 0)
	for page := 1; ; page++ {
		var response struct {
			TotalCount        int                `json:"total_count"`
			IncompleteResults bool               `json:"incomplete_results"`
			Items             []GithubRepository `json:"items"`
		}
		err := client.Get(fmt.Sprintf("search/repositories?q=%s&page=%v&per_page=%v", query, page, perPage), &response)
		if err != nil {
			return nil, err
		}
		if response.IncompleteResults {
			fmt.Fprintln(os.Stderr, "The search for template repositories timed out, some template repositories may be missing")
		}

		templates = append(templates, response.Items...)

		if len(response.Items) < perPage || len(templates) >= response.TotalCount || len(templates) >= maxSearchResults {
			break
		}
	}

	sort.Slice(templates, func(i, j int) bool {
		return strings.ToLower(templates[i].FullName) < strings.ToLower(templates[j].FullName)
	})

	return templates, nil
}

func PromptForTemplateRepository(templates []GithubRepository) (GithubRepository, error) {
	if len(templates) == 0 {
		return GithubRepository{}, errors.New("no template repositories found")
	}

	options := make([]string, 0, len(templates))
	for _, template := range templates {
		options = append(options, template.FullName)
	}

	i, err := prompt.Select(prompt.List{
		Message: "Select a template repository (ESC or Ctrl+C to cancel):",
		Options: options,
	})
	if err != nil {
		return GithubRepository{}, cancelled(err)
	}

	return templates[i], nil
}

// PromptForName asks for a name, proposing defaultName, until validate accepts it. The name has no spaces at its start
// and at its end.
func PromptForName(message string, defaultName string, validate func(name string) error) (string, error) {
	name, err := prompt.Input(message, defaultName, validate)
	if err != nil {
		return "", cancelled(err)
	}

	return name, nil
}

// CreateRepositoryFromTemplate creates a private repository with the full name, i.e. owner/name, from a template
// repository
func CreateRepositoryFromTemplate(client *api.RESTClient, template GithubRepository, fullName string) (GithubRepository, error) {
	owner, name, _ := strings.Cut(fullName, "/")
	body, err := json.Marshal(map[string]any{
		"owner":   owner,
		"name":    name,
		"private": true,
	})
	if err != nil {
		return GithubRepository{}, err
	}

	var response GithubRepository
	err = client.Post(fmt.Sprintf("repos/%s/generate", template.FullName), bytes.NewReader(body), &response)
	if err != nil {
		return GithubRepository{}, err
	}

	return response, nil
}

// WaitForRepositoryContent waits until the repository contains at least one commit. Repositories
// created from a template are populated asynchronously and cannot be forked before.
func WaitForRepositoryContent(client *api.RESTClient, repository GithubRepository, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var commits []struct {
			Sha string `json:"sha"`
		}
		err := client.Get(fmt.Sprintf("repos/%s/commits?per_page=1", repository.FullName), &commits)
		if err == nil && len(commits) > 0 {
			return nil
		}

		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("repository %s has no content after %v: %v", repository.FullName, timeout, err)
			}
			return fmt.Errorf("repository %s has no content after %v", repository.FullName, timeout)
		}

		time.Sleep(time.Second)
	}
}

// CreateFork forks the repository into the organization using the given name
func CreateFork(client *api.RESTClient, repository GithubRepository, org string, name string) (GithubRepository, error) {
	body, err := json.Marshal(map[string]any{
		"organization": org,
		"name":         name,
	})
	if err != nil {
		return GithubRepository{}, err
	}

	var response GithubRepository
	err = client.Post(fmt.Sprintf("repos/%s/forks", repository.FullName), bytes.NewReader(body), &response)
	if err != nil {
		return GithubRepository{}, err
	}

	return response, nil
}

// GithubWorkflow is a GitHub Actions workflow of a repository
type GithubWorkflow struct {
	Id    int64  `json:"id"`
	Path  string `json:"path"`
	State string `json:"state"`
}

// ListWorkflows returns the workflows of the repository. GitHub only knows the workflows of a fork after the first
// push to it, so a fork that was never pushed to has none yet.
func ListWorkflows(client *api.RESTClient, repository GithubRepository) ([]GithubWorkflow, error) {
	var workflows []GithubWorkflow
	perPage := 100
	for page := 1; ; page++ {
		var response struct {
			Workflows []GithubWorkflow `json:"workflows"`
		}
		err := client.Get(fmt.Sprintf("repos/%s/actions/workflows?page=%v&per_page=%v", repository.FullName, page, perPage), &response)
		if err != nil {
			return nil, err
		}

		workflows = append(workflows, response.Workflows...)

		if len(response.Workflows) < perPage {
			return workflows, nil
		}
	}
}

// EnableWorkflow enables the workflow of the repository, e.g. a workflow that was disabled manually
func EnableWorkflow(client *api.RESTClient, repository GithubRepository, workflow GithubWorkflow) error {
	return client.Put(fmt.Sprintf("repos/%s/actions/workflows/%d/enable", repository.FullName, workflow.Id), nil, nil)
}

// EnableActions enables GitHub Actions for the repository and keeps the actions it allows. GitHub does not run the
// workflows of a fork on events like push or schedule before, even though it reports Actions as enabled. It returns
// whether Actions was reported as disabled before.
func EnableActions(client *api.RESTClient, repository GithubRepository) (bool, error) {
	var permissions struct {
		Enabled        bool   `json:"enabled"`
		AllowedActions string `json:"allowed_actions"`
	}
	err := client.Get(fmt.Sprintf("repos/%s/actions/permissions", repository.FullName), &permissions)
	if err != nil {
		return false, err
	}

	settings := map[string]any{
		"enabled": true,
	}
	if permissions.AllowedActions != "" {
		settings["allowed_actions"] = permissions.AllowedActions
	}
	body, err := json.Marshal(settings)
	if err != nil {
		return false, err
	}

	err = client.Put(fmt.Sprintf("repos/%s/actions/permissions", repository.FullName), bytes.NewReader(body), nil)
	if err != nil {
		return false, err
	}

	return !permissions.Enabled, nil
}

// isCancelled checks if a prompt was cancelled by the user (Ctrl+C, ESC, etc.)
func isCancelled(err error) bool {
	return errors.Is(err, prompt.ErrCancelled)
}

// cancelled returns the error of a prompt that ended without an answer: Esc, Ctrl+C or Ctrl+D, or the end of the input,
// becomes "operation cancelled by user", and any other error stays as it is.
func cancelled(err error) error {
	if isCancelled(err) {
		return errors.New("operation cancelled by user")
	}
	return err
}
