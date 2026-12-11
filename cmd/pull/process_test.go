package pull

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/majikmate/gh-mmc/pkg/ghapi"
)

// git runs git in the folder and fails the test if it fails
func git(t *testing.T, folder string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = folder
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// TestProcessStudentsInParallel processes the students of a course at the same time against a fake GitHub and local
// remotes, and checks that every student repository is set up and pulled as when processed one after the other
func TestProcessStudentsInParallel(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	const n = 12
	tmp := t.TempDir()
	courseFolder := filepath.Join(tmp, "course")
	responses := map[string]fakeResponse{}
	students := []*student{}

	for i := range n {
		login := fmt.Sprintf("student%d", i)
		name := "class-course-" + login
		repo := "repos/org/" + name

		// The remote of the student repository has one commit more than the local clone for every second student
		remote := filepath.Join(tmp, "remotes", "org", name)
		git(t, tmp, "init", "--bare", remote)
		work := filepath.Join(tmp, "work", name)
		git(t, tmp, "clone", remote, work)
		if err := os.WriteFile(filepath.Join(work, "main.ts"), []byte("console.log(1)\n"), 0644); err != nil {
			t.Fatal(err)
		}
		git(t, work, "add", ".")
		git(t, work, "commit", "-m", "Start")
		git(t, work, "push", "origin", "main")
		git(t, tmp, "clone", remote, filepath.Join(courseFolder, "lastname"+login))
		if i%2 == 1 {
			if err := os.WriteFile(filepath.Join(work, "main.ts"), []byte("console.log(2)\n"), 0644); err != nil {
				t.Fatal(err)
			}
			git(t, work, "commit", "-am", "Change")
			git(t, work, "push", "origin", "main")
		}

		// Every third student was granted write access already, every fourth repository is behind the starter
		// repository
		collaborators := `[]`
		if i%3 == 0 {
			collaborators = fmt.Sprintf(`[{"login": "%s", "permissions": {"push": true}}]`, login)
		}
		mergeType := "none"
		if i%4 == 0 {
			mergeType = "fast-forward"
		}
		responses["GET "+repo] = fakeResponse{200, fmt.Sprintf(`{"name": "%s", "full_name": "org/%s", "html_url": "https://github.com/org/%s", "visibility": "private", "default_branch": "main"}`, name, name, name)}
		responses["GET "+repo+"/collaborators"] = fakeResponse{200, collaborators}
		responses["GET "+repo+"/invitations"] = fakeResponse{200, `[]`}
		responses["PUT "+repo+"/collaborators/"+login] = fakeResponse{201, `{}`}
		responses["GET "+repo+"/actions/workflows"] = fakeResponse{200, `{"workflows": [{"id": 1, "state": "active"}]}`}
		responses["GET "+repo+"/actions/permissions"] = fakeResponse{200, `{"enabled": true}`}
		responses["PUT "+repo+"/actions/permissions"] = fakeResponse{204, ``}
		responses["POST "+repo+"/merge-upstream"] = fakeResponse{200, fmt.Sprintf(`{"merge_type": "%s"}`, mergeType)}

		students = append(students, &student{
			githubUser: login,
			folder:     "lastname" + login,
			repoName:   name,
			membership: ghapi.MembershipActive,
		})
	}

	// The origin of every local clone is a local remote, whose path ends with the full name of the repository
	client, fake := newFakeClient(t, responses)
	starter := ghapi.GithubRepository{FullName: "org/class-course"}
	staff := map[string]bool{"teacher": true}

	lines := []string{}
	runInOrder(len(students), 4, func(i int) string {
		processStudent(client, students[i], "org", starter, staff, courseFolder)
		return students[i].line()
	}, func(line string) {
		lines = append(lines, line)
	})

	for i, s := range students {
		if len(s.errors) > 0 || s.invalid != nil {
			t.Fatalf("student %d failed: %v %v", i, s.errors, s.invalid)
		}
		want := actionClean
		switch {
		case i%3 != 0:
			want = labelUpdated
		case i%4 == 0:
			want = labelSynced
		case i%2 == 1:
			want = actionPulled
		}
		if !strings.HasPrefix(lines[i], want+": lastname"+s.githubUser+" ") {
			t.Errorf("line %d = %q, want label %s for %s", i, lines[i], want, s.githubUser)
		}
		if wantLocal := map[bool]string{true: actionPulled, false: actionClean}[i%2 == 1]; s.local != wantLocal {
			t.Errorf("student %d: local %q, want %q", i, s.local, wantLocal)
		}
		content, err := os.ReadFile(filepath.Join(courseFolder, s.folder, "main.ts"))
		if err != nil {
			t.Fatal(err)
		}
		if wantContent := map[bool]string{true: "console.log(2)\n", false: "console.log(1)\n"}[i%2 == 1]; string(content) != wantContent {
			t.Errorf("student %d: local main.ts %q, want %q", i, content, wantContent)
		}
	}

	// Only the students without write access are granted it, and no active workflow is enabled again
	granted := 0
	for _, r := range fake.requests {
		if strings.Contains(r, "/actions/workflows/") {
			t.Errorf("request %s, want no active workflow enabled", r)
		}
		if strings.HasPrefix(r, "PUT ") && strings.Contains(r, "/collaborators/") {
			granted++
		}
	}
	if want := n - (n+2)/3; granted != want {
		t.Errorf("granted write access %d times, want %d", granted, want)
	}
}
