package pull

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MakeNowJust/heredoc"
	"github.com/cli/cli/v2/pkg/cmdutil"
	"github.com/cli/go-gh/v2"
	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/majikmate/gh-mmc/pkg/ghapi"
	"github.com/majikmate/gh-mmc/pkg/mmc"
	"github.com/spf13/cobra"
)

const (
	// maxRepoNameLength is the maximum length of a GitHub repository name
	maxRepoNameLength = 100

	// contentTimeout is the time to wait for a repository created from a template or forked to be populated
	contentTimeout = 60 * time.Second

	// defaultJobs is the number of repositories that are processed at the same time by default. GitHub allows up to
	// 100 concurrent requests and 900 points per minute, i.e. 1 point for every GET and 5 for every other request. A
	// student repository makes up to 3 requests at the same time, i.e. up to 48 for 16 student repositories. An
	// existing student repository costs about 15 points per run, so a course with 30 students stays at about half of
	// the points per minute, even if the run takes less than a minute.
	defaultJobs = 16
)

// repoNamePattern matches the characters GitHub allows in repository names
var repoNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// student is the state of a student of the course
type student struct {
	name       string
	githubUser string
	email      string
	// folder is the folder of the local clone of the student repository in the course folder
	folder string
	// repoName is the name of the student repository
	repoName   string
	membership ghapi.MembershipStatus
	// repository is the student repository on GitHub, if it exists
	repository     ghapi.GithubRepository
	hasWriteAccess bool
	created        bool
	// changes are the changes made to an existing student repository on GitHub, e.g. made private
	changes []string
	// local is the action taken for the local clone, i.e. cloned, pulled or clean
	local string
	// synced is set if changes of the starter repository were merged into the student repository
	synced bool
	// invalid is the reason why the student repository on GitHub is invalid
	invalid error
	// errors are the errors that occurred for the student
	errors []string
}

// String returns the local folder and the URL of the student repository, i.e.
// lastname.firstname (https://github.com/org/repository), or the GitHub user of the student if there is no student
// repository
func (s *student) String() string {
	if s.repository.HtmlUrl == "" {
		return fmt.Sprintf("%s (%s)", s.folder, s.githubUser)
	}
	return fmt.Sprintf("%s (%s)", s.folder, mmc.Cyan(s.repository.HtmlUrl))
}

// fail records an error of the student
func (s *student) fail(err error) {
	s.errors = append(s.errors, err.Error())
}

// line returns the line of the student in the list of repositories, labeled with the most important outcome
func (s *student) line() string {
	switch {
	case s.invalid != nil:
		return fmt.Sprintf("%s: %s: %v", labelInvalid, s, s.invalid)
	case len(s.errors) > 0:
		return fmt.Sprintf("%s: %s: %s", labelFailed, s, strings.Join(s.errors, "; "))
	case s.membership == ghapi.MembershipInvited || s.membership == ghapi.MembershipPending:
		return fmt.Sprintf("%s: %s", labelPending, s)
	case s.created:
		return fmt.Sprintf("%s: %s", labelCreated, s)
	case len(s.changes) > 0:
		details := slices.Clone(s.changes)
		if s.synced {
			details = append(details, "synced")
		}
		return fmt.Sprintf("%s: %s, %s", labelUpdated, s, strings.Join(details, ", "))
	case s.synced:
		return fmt.Sprintf("%s: %s", labelSynced, s)
	case s.local == "":
		return fmt.Sprintf("%s: %s", actionClean, s)
	}
	return fmt.Sprintf("%s: %s", s.local, s)
}

// status returns the status of the student in the course
func (s *student) status() string {
	switch {
	case s.invalid != nil:
		return statusInvalid
	case len(s.errors) > 0:
		return statusFailed
	case s.membership == ghapi.MembershipInvited:
		return statusInvited
	case s.membership == ghapi.MembershipPending:
		return statusPending
	case s.created:
		return statusCreated
	}
	return statusExisting
}

// checkStarter checks the starter repository of a course against its template repository. An existing starter
// repository must have been created from the template repository of the course, e.g. by a previous run. A course
// without a template repository has no template to create the starter repository from, so its starter repository
// must exist already, and it is not checked against a template.
func checkStarter(starter ghapi.GithubRepository, starterExists bool, starterURL, templateURL, templateFullName, course string) error {
	if templateFullName == "" {
		if !starterExists {
			return fmt.Errorf("starter repository %s does not exist, and course %s has no template repository to create it from", starterURL, course)
		}
		return nil
	}
	if starterExists && (starter.TemplateRepository == nil || !strings.EqualFold(starter.TemplateRepository.FullName, templateFullName)) {
		return fmt.Errorf("starter repository %s exists already, but was not created from %s", starterURL, templateURL)
	}
	return nil
}

func NewCmdPull(f *cmdutil.Factory) *cobra.Command {
	var jobs int

	cmd := &cobra.Command{
		Use:   "pull",
		Short: "Creates a course, or sets up, syncs, clones and pulls the repositories of a course",
		Long: heredoc.Doc(`

			Creates a course, or sets up the repositories of a course on GitHub and synchronizes
			the student repositories with the starter repository, and clones and pulls them.

			The command can be run in a course folder, in a classroom folder or in any folder
			below them. It searches the course root first, i.e. the folder containing the .mmc
			folder with the course.json file, and then the classroom root, i.e. the folder
			containing the .mmc folder with the classroom.json file. If it finds neither, it
			aborts with an error. It always operates in the root it found and returns to the
			current folder afterwards.

			Run within a classroom outside of a course, the command creates a new course. The
			user will be prompted to select a template repository from all template
			repositories that are not archived in the template organizations of the classroom,
			which are selected by gh mmc init, and to enter the name of the course. The name of the template repository is proposed as course name. The
			course folder <course> is created in the classroom folder, with the file
			<course>/.mmc/course.json containing the URLs of the template repository and of the
			starter repository <classroom>-<course> in the organization of the classroom.

			Run within a course, the command sets up the course with the metadata of the
			course.json file. The name of the course folder is the name of the course.

			The starter repository is created from the template repository unless it exists
			already. An existing starter repository must have been created from the template
			repository. A course whose course.json has an empty TemplateRepository has no
			template repository, e.g. because its starter repository was moved from another
			course: its starter repository must exist already, and it is not checked against a
			template repository. The starter repository is always private, whether the template
			repository is public or private, so that the student repositories forked from it
			are private as well. An existing starter or student repository that is not private
			is made private.

			For every student in the classroom, the starter repository is forked into the
			organization of the classroom as student repository
			<classroom>-<course>-<github user>, and <github user> is granted write access to
			it. Students must be members of the organization of the classroom. Students that
			are not are invited to the organization, unless an invitation is pending already.
			Their student repositories cannot be created before they accepted the invitation:
			run the command again afterwards.
			Inviting requires the user to be an owner of the organization and the gh token to
			have the admin:org scope. If it does not have it, the scope is added for inviting,
			which requires to authenticate in the browser, and removed again afterwards
			without any interaction, even if the command fails or is interrupted.

			There is only one student repository per student in a course, named after the
			GitHub user of the student. A student repository on GitHub is invalid if its
			student is not a member of the organization, or if any other user than the logged
			in user and the organization owners has write access to it. It is invalid as well
			if forking the starter repository returns another repository than the student
			repository, e.g. because its name was taken in the meantime. Invalid student
			repositories are only reported: they are neither changed on GitHub, nor cloned or
			pulled. Fix them on GitHub. A valid student repository that exists already is left
			as is if the student has write access to it already, except that GitHub Actions is
			enabled on every run, and every workflow that is disabled: GitHub does not run the
			workflows of a fork on events like push or schedule before Actions is enabled for
			it, even though it reports Actions as enabled, and only knows the workflows of a
			fork after the first push to it. Repositories are never deleted, neither on GitHub
			nor locally.

			The default branch of every valid student repository on GitHub is synchronized
			with the starter repository before it is cloned or pulled, so that the students
			can pull the changes of the starter repository, e.g. example code that shall be
			distributed to the students, and the local clones have the latest state. Student
			repositories created in the same run are up to date already. Student repositories
			whose changes conflict with the changes of the starter repository cannot be
			synchronized and are reported as error.

			The starter repository is always cloned into a folder named after the classroom.
			Every student repository is cloned into the folder lastname.firstname of the course
			folder, made from the part of the email of the student before the @, which is
			firstname.lastname. Repositories that are cloned already are pulled from their
			default branch. Local changes are stashed before pulling and restored afterwards.
			Every valid student repository that is available on GitHub is cloned or pulled,
			even if it could not be set up or synchronized completely.

			The starter repository and the student repositories are processed in parallel, up
			to --jobs repositories at the same time, 16 by default, since nearly all of the
			time is spent waiting for GitHub. The steps of a student repository that do not
			depend on each other run at the same time as well, e.g. granting write access,
			enabling the workflows, and synchronizing and pulling it. --jobs 1 processes the
			repositories one after the other. Student repositories are forked one at a time,
			though, since GitHub refuses to create many forks at the same time. If GitHub
			refuses a fork for its rate limit anyway, the command waits as long as GitHub asks,
			up to 2 minutes, and tries again, up to 3 times.

			The command lists the starter repository first and then every student once, in the
			order of the students, by the local folder and the URL of the repository, e.g.
			Pulled: lastname.firstname (https://github.com/org/repo). The label tells what
			happened: Created, Updated (made private, write access granted or workflows
			enabled), Synced (changes of the starter repository merged), Cloned, Pulled, or
			Clean if nothing changed, or Pending if the invitation of the student is not
			accepted yet, Invalid or Failed. At the end, a table summarizes the status of the
			students in the course.`),
		Example: heredoc.Doc(`
			$ gh mmc pull
			$ gh mmc pull --jobs 1`),
		Run: func(cmd *cobra.Command, args []string) {
			if jobs < 1 {
				mmc.Fatal(fmt.Errorf("--jobs must be at least 1, not %d", jobs))
			}
			Run(jobs)
		},
	}

	cmd.Flags().IntVarP(&jobs, "jobs", "j", defaultJobs, "Number of repositories that are set up, synchronized, cloned and pulled at the same time")

	return cmd
}

// Run creates a new course in the classroom root, or sets up the course of the course root, synchronizes the student
// repositories with the starter repository, and clones and pulls the repositories of the course, up to jobs
// repositories at the same time
func Run(jobs int) {
	// The course root is searched first, then the classroom root
	courseFolder, err := mmc.FindCourseFolder()
	isNewCourse := errors.Is(err, mmc.ErrCourseNotFound)
	if err != nil && !isNewCourse {
		mmc.Fatal(err)
	}

	classroomFolder, err := mmc.FindClassroomFolder()
	if err != nil {
		if isNewCourse && errors.Is(err, mmc.ErrClassroomNotFound) {
			err = errors.New("no course or classroom found: run `gh mmc init` to create a classroom, or change to a classroom or course folder")
		}
		mmc.Fatal(err)
	}

	// Execute in the course root, or in the classroom root for a new course, and return to the current folder
	// afterwards
	root := courseFolder
	if isNewCourse {
		root = classroomFolder
	}
	restore, err := mmc.ChangeToFolder(root)
	if err != nil {
		mmc.Fatal(err)
	}
	defer restore()

	c, err := mmc.LoadClassroom()
	if err != nil {
		mmc.Fatal(err)
	}

	org := c.Organization.Login
	if org == "" {
		mmc.Fatal(errors.New("no organization found in classroom: run `gh mmc init` to select the organization"))
	}

	classroom := c.Classroom.Name
	if !repoNamePattern.MatchString(classroom) {
		mmc.Fatal(fmt.Errorf("classroom name %s may only contain letters, digits, '-', '_' and '.': rename the classroom folder", classroom))
	}

	if len(c.Students) == 0 {
		mmc.Fatal(errors.New("no students found in classroom: run `gh mmc init` to read the accounts"))
	}
	for _, s := range c.Students {
		if !repoNamePattern.MatchString(s.GithubUser) {
			mmc.Fatal(fmt.Errorf("student %s has an invalid GitHub user %q: fix the accounts file and run `gh mmc init`", s.Name, s.GithubUser))
		}
	}

	client, err := api.DefaultRESTClient()
	if err != nil {
		mmc.Fatal(fmt.Errorf("failed to create gh client: %v", err))
	}

	// The URLs of the template repository and of the starter repository of the course
	var course, templateURL, starterURL string
	if isNewCourse {
		templateOrgs := c.TemplateOrganizationLogins()
		if len(templateOrgs) == 0 {
			mmc.Fatal(errors.New("no template organizations found in classroom: run `gh mmc init` to select the organizations containing template repositories"))
		}

		fmt.Printf("Searching template repositories in %s...\n", strings.Join(templateOrgs, ", "))
		templates, err := ghapi.ListTemplateRepositories(client, templateOrgs)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to search template repositories: %v", err))
		}

		template, err := ghapi.PromptForTemplateRepository(templates)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to get template repository: %v", err))
		}

		course, err = ghapi.PromptForName("Name of the course:", template.Name, func(course string) error {
			if !repoNamePattern.MatchString(course) || strings.HasPrefix(course, ".") {
				return errors.New("the course name may only contain letters, digits, '-', '_' and '.' and must not start with '.'")
			}
			for _, s := range c.Students {
				if name := mmc.StudentRepositoryName(classroom, course, s.GithubUser); len(name) > maxRepoNameLength {
					return fmt.Errorf("the repository name %s is longer than %d characters", name, maxRepoNameLength)
				}
			}
			if _, err := os.Stat(filepath.Join(classroomFolder, course)); err == nil {
				return fmt.Errorf("the folder %s exists already in the classroom folder", course)
			}
			return nil
		})
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to get course name: %v", err))
		}

		courseFolder = filepath.Join(classroomFolder, course)
		templateURL = template.HtmlUrl
		starterURL = ghapi.RepositoryURL(org + "/" + mmc.StarterRepositoryName(classroom, course))
	} else {
		crs, err := mmc.LoadCourse()
		if err != nil {
			mmc.Fatal(err)
		}
		course = crs.Name
		if !repoNamePattern.MatchString(course) {
			mmc.Fatal(fmt.Errorf("course name %s may only contain letters, digits, '-', '_' and '.': rename the course folder", course))
		}
		templateURL = crs.TemplateRepository
		starterURL = crs.StarterRepository
	}

	// A course without a template repository, i.e. an empty TemplateRepository in course.json, has a starter
	// repository that was not created from a template, e.g. one that was moved from another course
	var templateFullName string
	if templateURL != "" {
		templateFullName, err = ghapi.FullNameFromURL(templateURL)
		if err != nil {
			mmc.Fatal(fmt.Errorf("invalid template repository of course %s: %v", course, err))
		}
	}
	starterFullName, err := ghapi.FullNameFromURL(starterURL)
	if err != nil {
		mmc.Fatal(fmt.Errorf("invalid starter repository of course %s: %v", course, err))
	}

	// The logged in user, the owners and the members of the organization and the starter repository are independent
	// of each other, so they are requested at the same time. An existing starter repository is checked for content
	// right away, since it cannot be forked before.
	var (
		me                              ghapi.GitHubUser
		owners                          []ghapi.GitHubUser
		membership                      *ghapi.OrganizationMembership
		starter                         ghapi.GithubRepository
		meErr, ownersErr, membershipErr error
		starterErr, starterContentErr   error
	)
	parallel(
		func() { me, meErr = ghapi.GetCurrentUser(client) },
		func() { owners, ownersErr = ghapi.ListOrganizationOwners(client, org) },
		func() { membership, membershipErr = ghapi.LoadOrganizationMembership(client, org) },
		func() {
			starter, starterErr = ghapi.GetRepository(client, starterFullName)
			if starterErr == nil {
				starterContentErr = ghapi.WaitForRepositoryContent(client, starter, contentTimeout)
			}
		},
	)

	// The logged in user and the organization owners may have write access to student repositories
	if meErr != nil {
		mmc.Fatal(fmt.Errorf("failed to get logged in user: %v", meErr))
	}
	if ownersErr != nil {
		mmc.Fatal(fmt.Errorf("failed to list owners of organization %s: %v", org, ownersErr))
	}
	staff := map[string]bool{strings.ToLower(me.Login): true}
	for _, o := range owners {
		staff[strings.ToLower(o.Login)] = true
	}

	// Students must be members of the organization
	if membershipErr != nil {
		mmc.Fatal(membershipErr)
	}

	starterExists := starterErr == nil
	if starterErr != nil && !ghapi.IsNotFound(starterErr) {
		mmc.Fatal(fmt.Errorf("failed to get starter repository %s: %v", starterURL, starterErr))
	}
	err = checkStarter(starter, starterExists, starterURL, templateURL, templateFullName, course)
	if err != nil {
		mmc.Fatal(err)
	}

	if isNewCourse {
		err = os.Mkdir(courseFolder, 0755)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to create course folder %s: %v", courseFolder, err))
		}
		err = mmc.NewCourse(templateURL, starterURL).Save(courseFolder)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to save course: %v", err))
		}
		fmt.Printf("Created course folder: %s\n", courseFolder)
	}

	starterChanges := []string{}
	if !starterExists {
		template, err := ghapi.GetRepository(client, templateFullName)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to get template repository %s: %v", templateURL, err))
		}
		starter, err = ghapi.CreateRepositoryFromTemplate(client, template, starterFullName)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to create starter repository %s from %s: %v", starterURL, templateURL, err))
		}
		starterChanges = append(starterChanges, starterCreated)
	}

	// The starter repository must be private, whatever the visibility of the template repository, so that
	// the student repositories forked from it are private as well
	if !starter.IsPrivate() {
		private, err := ghapi.SetRepositoryPrivate(client, starter)
		if err != nil {
			mmc.Fatal(fmt.Errorf("failed to make starter repository %s private: %v", starter.HtmlUrl, err))
		}
		starter = private
		starterChanges = append(starterChanges, "made private")
	}

	// A starter repository created from a template is populated asynchronously
	if !starterExists {
		starterContentErr = ghapi.WaitForRepositoryContent(client, starter, contentTimeout)
	}
	if starterContentErr != nil {
		mmc.Fatal(starterContentErr)
	}

	students := make([]*student, 0, len(c.Students))
	invitees := make([]ghapi.Invitee, 0, len(c.Students))
	for _, cs := range c.Students {
		students = append(students, &student{
			name:       cs.Name,
			githubUser: cs.GithubUser,
			email:      cs.Email,
			folder:     cs.FolderName(),
			repoName:   mmc.StudentRepositoryName(classroom, course, cs.GithubUser),
		})
		invitees = append(invitees, ghapi.Invitee{Login: cs.GithubUser, Email: cs.Email})
	}

	// Students that are neither members nor invited are invited to the organization
	client, inviteErrs := membership.InviteMissing(client, invitees)
	for _, s := range students {
		s.membership = membership.Status(s.githubUser, s.email)
		if err := inviteErrs[strings.ToLower(s.githubUser)]; err != nil {
			s.fail(err)
		} else if s.membership == ghapi.MembershipNone {
			s.fail(fmt.Errorf("%s is not a member of organization %s", s.githubUser, org))
		}
	}

	// The starter repository and the students are processed by up to jobs at the same time, since nearly all of the
	// time is spent waiting for GitHub. The starter repository is the first line of the list of repositories, and its
	// local folder is always named after the classroom. Every student is processed completely before the line of the
	// student is printed, so that every student appears only once in the list of repositories, and the lines are
	// printed in the order of the students.
	starterFailed := false
	runInOrder(len(students)+1, jobs, func(i int) string {
		if i == 0 {
			line, err := pullStarter(client, starter, starterChanges, classroom, filepath.Join(courseFolder, classroom))
			starterFailed = err != nil
			return line
		}
		s := students[i-1]
		processStudent(client, s, org, starter, staff, courseFolder)
		return s.line()
	}, func(line string) {
		fmt.Println(line)
	})

	// All jobs are done, so their results can be read
	failed := starterFailed
	statuses := make([]string, 0, len(students))
	for _, s := range students {
		statuses = append(statuses, s.status())
		failed = failed || s.invalid != nil || len(s.errors) > 0
	}

	printCourseTable(course, org, statuses)

	if failed {
		os.Exit(1)
	}
}

// Status of a student in a course
const (
	statusExisting = "Existing"
	statusCreated  = "Created"
	statusInvited  = "Invited"
	statusPending  = "Pending"
	statusInvalid  = "Invalid"
	statusFailed   = "Failed"
)

// printCourseTable prints an overview of the status of the students in the course, omitting the statuses no student
// has
func printCourseTable(course, org string, statuses []string) {
	count := make(map[string]int)
	for _, status := range statuses {
		count[status]++
	}

	rows := [][]string{}
	for _, status := range []struct{ name, meaning string }{
		{statusExisting, "repository existed already"},
		{statusCreated, "repository created now"},
		{statusInvited, "invited now, no repository yet"},
		{statusPending, "invitation pending, no repository yet"},
		{statusInvalid, "invalid repository on GitHub, see above"},
		{statusFailed, "failed, see above"},
	} {
		if count[status.name] > 0 {
			rows = append(rows, []string{status.name, strconv.Itoa(count[status.name]), status.meaning})
		}
	}

	mmc.Table{
		Title:        fmt.Sprintf("Course %s in organization %s:", course, org),
		Header:       []string{"Status", "Students", "Meaning"},
		Rows:         rows,
		Footer:       []string{"Total", strconv.Itoa(len(statuses)), ""},
		RightAligned: map[int]bool{1: true},
	}.Print()
}

// pullStarter clones or pulls the starter repository into the folder and returns its line in the list of
// repositories, labeled with the most important outcome
func pullStarter(client *api.RESTClient, starter ghapi.GithubRepository, changes []string, classroom, folder string) (string, error) {
	action, err := syncClone(client, starter, folder)
	line := fmt.Sprintf("%s (%s)", classroom, mmc.Cyan(starter.HtmlUrl))
	switch {
	case err != nil:
		return fmt.Sprintf("%s: %s: %v", labelFailed, line, err), err
	case slices.Contains(changes, starterCreated):
		return fmt.Sprintf("%s: %s", labelCreated, line), nil
	case len(changes) > 0:
		return fmt.Sprintf("%s: %s, %s", labelUpdated, line, strings.Join(changes, ", ")), nil
	}
	return fmt.Sprintf("%s: %s", action, line), nil
}

// findStudentRepository returns the student repository on GitHub, or an empty repository if it does not exist. GitHub
// answers a request for a renamed or transferred repository with the repository under its new name, which is not the
// student repository.
func findStudentRepository(client *api.RESTClient, org string, s *student) (ghapi.GithubRepository, error) {
	fullName := org + "/" + s.repoName
	repository, err := ghapi.GetRepository(client, fullName)
	if ghapi.IsNotFound(err) {
		return ghapi.GithubRepository{}, nil
	}
	if err != nil {
		return ghapi.GithubRepository{}, err
	}
	if !strings.EqualFold(repository.FullName, fullName) {
		return ghapi.GithubRepository{}, nil
	}
	return repository, nil
}

// processStudent checks the student repository on GitHub, sets it up for a member of the organization and
// synchronizes it with the starter repository on GitHub. Then it clones or pulls it, so that its local clone has the
// latest state. Invalid student repositories are only reported, they are neither changed nor cloned or pulled.
func processStudent(client *api.RESTClient, s *student, org string, starter ghapi.GithubRepository, staff map[string]bool, courseFolder string) {
	repository, err := findStudentRepository(client, org, s)
	if err != nil {
		s.fail(fmt.Errorf("failed to get the student repository %s/%s: %v", org, s.repoName, err))
		return
	}
	s.repository = repository

	checkStudentRepository(client, s, org, staff)
	if s.invalid != nil || s.membership != ghapi.MembershipActive || len(s.errors) > 0 {
		return
	}

	exists := s.repository.FullName != ""
	repository, changes, err := setupStudentRepository(client, org, starter, s)
	if s.invalid != nil {
		return
	}
	s.repository = repository
	s.created = !exists && s.repository.FullName != ""
	setUp := err == nil
	if err != nil {
		s.fail(err)
	}
	if s.repository.FullName == "" {
		s.changes = changes
		return
	}

	// Granting write access, enabling the workflows, and synchronizing and pulling the student repository do not
	// depend on each other, so they run at the same time. Student repositories are synchronized with the starter
	// repository on GitHub before they are pulled, so that the local clones have the latest state. Forks created in
	// this run are up to date with the starter repository already. Available student repositories are cloned or
	// pulled, even if they could not be set up or synchronized completely.
	var (
		granted, enabled                       bool
		mergeType                              string
		grantErr, enableErr, syncErr, cloneErr error
	)
	parallel(
		func() {
			if setUp && !s.hasWriteAccess {
				grantErr = ghapi.AddCollaborator(client, s.repository, s.githubUser, "push")
				granted = grantErr == nil
			}
		},
		func() {
			if setUp {
				enabled, enableErr = enableWorkflows(client, s.repository)
			}
		},
		func() {
			if !s.created {
				branch := s.repository.DefaultBranch
				if branch == "" {
					branch = "main"
				}
				mergeType, syncErr = ghapi.MergeUpstream(client, s.repository, branch)
			}
			s.local, cloneErr = syncClone(client, s.repository, filepath.Join(courseFolder, s.folder))
		},
	)

	if granted {
		changes = append(changes, "granted "+s.githubUser+" write access")
	}
	if enabled {
		changes = append(changes, "enabled workflows")
	}
	s.changes = changes
	s.synced = !s.created && syncErr == nil && mergeType != syncUpToDate
	for _, err := range []error{
		wrapError(grantErr, "failed to grant %s write access", s.githubUser),
		enableErr,
		wrapError(syncErr, "failed to sync with the starter repository"),
		cloneErr,
	} {
		if err != nil {
			s.fail(err)
		}
	}
}

// wrapError prefixes the error with the message, or returns nil if there is no error
func wrapError(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %v", fmt.Sprintf(format, args...), err)
}

// checkStudentRepository checks if the student repository on GitHub is valid. It is invalid if the student is not a
// member of the organization, or if any other user than the staff has write access to it. It also notes if the student
// has write access to it.
func checkStudentRepository(client *api.RESTClient, s *student, org string, staff map[string]bool) {
	if s.repository.FullName == "" {
		return
	}

	if s.membership != ghapi.MembershipActive {
		s.invalid = fmt.Errorf("the student repository exists, although %s is not a member of organization %s", s.githubUser, org)
		return
	}

	writers, err := ghapi.ListUsersWithWriteAccess(client, s.repository)
	if err != nil {
		s.fail(fmt.Errorf("failed to list users with write access: %v", err))
		return
	}

	others := []string{}
	for _, w := range writers {
		if strings.EqualFold(w, s.githubUser) {
			s.hasWriteAccess = true
		} else if !staff[strings.ToLower(w)] {
			others = append(others, w)
		}
	}
	if len(others) > 0 {
		s.invalid = fmt.Errorf("other users have write access: %s", strings.Join(others, ", "))
	}
}

// forkMu makes sure that only one fork is created at a time. GitHub refuses to create many forks at the same time
// with 429 Too Many Requests.
var forkMu sync.Mutex

const (
	// maxForkAttempts is the number of times creating a fork is attempted if GitHub refuses it for its rate limit
	maxForkAttempts = 3

	// maxForkWait is the longest time to wait for GitHub's rate limit before trying to create a fork again. If
	// GitHub asks to wait longer, the fork fails, and running the command again later creates it.
	maxForkWait = 2 * time.Minute
)

// sleep waits for the duration, and is replaced by tests
var sleep = time.Sleep

// createFork forks the starter repository into the student repository with the name, one fork at a time. If GitHub
// refuses it for its rate limit, it waits as long as GitHub asks and tries again.
func createFork(client *api.RESTClient, starter ghapi.GithubRepository, org, name string) (ghapi.GithubRepository, error) {
	forkMu.Lock()
	defer forkMu.Unlock()

	for attempt := 1; ; attempt++ {
		fork, err := ghapi.CreateFork(client, starter, org, name)
		wait, limited := ghapi.RateLimitWait(err, time.Now())
		if !limited || attempt == maxForkAttempts || wait > maxForkWait {
			return fork, err
		}
		fmt.Fprintf(os.Stderr, "GitHub's rate limit refused to fork %s/%s, trying again in %v...\n", org, name, wait.Round(time.Second))
		sleep(wait)
	}
}

// setupStudentRepository forks the starter repository into the student repository unless it exists already, and makes
// sure it is private. It returns the student repository and the changes made to it. On errors, it returns the student
// repository as well if it exists. If GitHub returns another repository than the requested fork, the student
// repository is marked invalid, since there is only one student repository per student in a course.
func setupStudentRepository(client *api.RESTClient, org string, starter ghapi.GithubRepository, s *student) (ghapi.GithubRepository, []string, error) {
	repository := s.repository
	if repository.FullName == "" {
		fork, err := createFork(client, starter, org, s.repoName)
		if err != nil {
			return ghapi.GithubRepository{}, nil, fmt.Errorf("failed to fork %s: %v", starter.FullName, err)
		}
		if !strings.EqualFold(fork.Name, s.repoName) {
			s.invalid = fmt.Errorf("forking returned the repository %s (%s) instead of the student repository, but there is only one student repository per student in a course", fork.Name, fork.HtmlUrl)
			return ghapi.GithubRepository{}, nil, nil
		}
		repository = fork
	}

	changes := []string{}

	// Student repositories must be private, e.g. if forked before the starter repository was made private
	if !repository.IsPrivate() {
		private, err := ghapi.SetRepositoryPrivate(client, repository)
		if err != nil {
			return repository, changes, fmt.Errorf("failed to make it private: %v", err)
		}
		repository = private
		changes = append(changes, "made private")
	}

	return repository, changes, nil
}

// enableWorkflows enables all workflows of the student repository that are not active, and GitHub Actions for it.
// GitHub does not run the workflows of a fork on events like push or schedule before Actions is enabled for it, even
// though it reports Actions as enabled and the workflows as active, so Actions is enabled on every run. An active
// workflow runs once Actions is enabled, so enabling it again would only cost a request. GitHub only knows the
// workflows of a fork after the first push to it. It returns whether Actions or a workflow was reported as disabled
// before.
func enableWorkflows(client *api.RESTClient, repository ghapi.GithubRepository) (bool, error) {
	// The workflows and GitHub Actions are enabled at the same time
	var (
		enabled, wasDisabled bool
		workflowsErr         error
		actionsErr           error
	)
	parallel(
		func() {
			workflows, err := ghapi.ListWorkflows(client, repository)
			if err != nil {
				workflowsErr = fmt.Errorf("failed to list workflows: %v", err)
				return
			}
			for _, w := range workflowsToEnable(workflows) {
				if err := ghapi.EnableWorkflow(client, repository, w); err != nil {
					workflowsErr = fmt.Errorf("failed to enable workflow %s: %v", w.Path, err)
					return
				}
				enabled = true
			}
		},
		func() {
			var err error
			wasDisabled, err = ghapi.EnableActions(client, repository)
			if err != nil {
				actionsErr = fmt.Errorf("failed to enable GitHub Actions: %v", err)
			}
		},
	)

	switch {
	case workflowsErr != nil && actionsErr != nil:
		return enabled || wasDisabled, fmt.Errorf("%v; %v", workflowsErr, actionsErr)
	case workflowsErr != nil:
		return enabled || wasDisabled, workflowsErr
	}
	return enabled || wasDisabled, actionsErr
}

// workflowsToEnable returns the workflows that are disabled, e.g. manually, for inactivity or in a fork. Active
// workflows need not be enabled, and the workflow of a deleted workflow file cannot run anymore.
func workflowsToEnable(workflows []ghapi.GithubWorkflow) []ghapi.GithubWorkflow {
	disabled := []ghapi.GithubWorkflow{}
	for _, w := range workflows {
		if w.State != "active" && w.State != "deleted" {
			disabled = append(disabled, w)
		}
	}
	return disabled
}

// syncUpToDate is the merge type of a student repository that was up to date with the starter repository already
const syncUpToDate = "none"

// Actions taken for a local clone
const (
	actionCloned = "Cloned"
	actionPulled = "Pulled"
	actionClean  = "Clean"
)

// Labels of the lines in the list of repositories besides the actions taken for local clones
const (
	labelInvalid = "Invalid"
	labelFailed  = "Failed"
	labelPending = "Pending"
	labelCreated = "Created"
	labelUpdated = "Updated"
	labelSynced  = "Synced"
)

// starterCreated is the change of a starter repository created in this run
const starterCreated = "created"

// syncClone clones the repository into the folder unless it is cloned there already, and pulls it from its default
// branch otherwise. It fails if the folder exists, but is not a clone of the repository. It returns the action taken,
// which is clean if pulling did not change anything.
func syncClone(client *api.RESTClient, repository ghapi.GithubRepository, folder string) (string, error) {
	if _, err := os.Stat(folder); err == nil {
		if !mmc.IsCloneOf(folder, repository.FullName) {
			return "", fmt.Errorf("folder %s exists, but is not a clone of %s", folder, repository.FullName)
		}
		before, _ := gitHead(folder)
		if err := pullRepository(folder, repository.DefaultBranch); err != nil {
			return "", err
		}
		if after, _ := gitHead(folder); before != "" && before == after {
			return actionClean, nil
		}
		return actionPulled, nil
	}

	// Forks are populated asynchronously
	err := ghapi.WaitForRepositoryContent(client, repository, contentTimeout)
	if err != nil {
		return "", err
	}

	_, stderr, err := gh.Exec("repo", "clone", repository.FullName, folder)
	if err != nil {
		return "", fmt.Errorf("failed to clone %s: %v: %s", repository.FullName, err, strings.TrimSpace(stderr.String()))
	}

	return actionCloned, nil
}

// gitHead returns the commit HEAD refers to in the git repository in the folder
func gitHead(folder string) (string, error) {
	out, err := exec.Command("git", "-C", folder, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// pullRepository safely pulls a repository using autostash to preserve local changes
// This ensures we get the latest content while preserving any uncommitted student work
func pullRepository(repoPath, defaultBranch string) error {
	if defaultBranch == "" {
		defaultBranch = "main" // fallback to main if not specified
	}

	// Pull with autostash - this handles fetch, merge, and stashing automatically
	pullCmd := exec.Command("git", "pull", "--autostash", "origin", defaultBranch)
	pullCmd.Dir = repoPath
	var pullOut bytes.Buffer
	pullCmd.Stdout = &pullOut
	pullCmd.Stderr = &pullOut
	if err := pullCmd.Run(); err != nil {
		return fmt.Errorf("git pull failed: %v\nOutput: %s", err, pullOut.String())
	}

	return nil
}
