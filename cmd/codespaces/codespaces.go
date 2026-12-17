package codespaces

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MakeNowJust/heredoc"
	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/majikmate/gh-mmc/pkg/ghapi"
	"github.com/majikmate/gh-mmc/pkg/mmc"
	"github.com/spf13/cobra"
)

func NewCmdCodespaces() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "codespaces",
		Short: "Manage codespaces for organizations",
		Long: heredoc.Doc(`
		
			Manage codespaces owned by organizations, including listing and removing them.

			When run within a course folder, the commands only show the codespaces of the
			starter repository and the student repositories of the course. When run within a
			classroom folder outside of a course, they show the codespaces of all courses of
			the classroom. Otherwise, they show all codespaces of the organization.

			The organization is looked up from the classroom metadata if it exists, 
			otherwise you will be prompted to select an organization from your available 
			organizations.

			Managing the codespaces of an organization requires the user to be an owner of
			the organization and the gh token to have the admin:org scope. If it does not
			have it, the scope is added, which requires to authenticate in the browser, and
			removed again afterwards without any interaction, even if the command fails or
			is interrupted.`),
	}

	cmd.AddCommand(NewCmdCodespacesList())
	cmd.AddCommand(NewCmdCodespacesRm())

	return cmd
}

func NewCmdCodespacesList() *cobra.Command {
	var orgName string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all codespaces owned by a specific organization",
		Long: heredoc.Doc(`
		
			Lists all codespaces owned by a specific organization, including their active 
			state and machine information.

			When run within a course folder, only shows the codespaces of the starter
			repository and the student repositories of the course. When run within a
			classroom folder outside of a course, shows the codespaces of all courses of the
			classroom. Otherwise, shows all codespaces of the organization.

			The organization is looked up from the classroom metadata if it exists, 
			otherwise you will be prompted to select an organization from your available 
			organizations.

			For each codespace, the command shows detailed information including machine
			specifications, prebuild status, and last usage time.

			Listing the codespaces of an organization requires the user to be an owner of the
			organization and the gh token to have the admin:org scope. If it does not have
			it, the scope is added for listing, which requires to authenticate in the
			browser, and removed again afterwards without any interaction, even if the
			command fails or is interrupted.`),
		Example: `$ gh mmc codespaces list
$ gh mmc codespaces list --org my-org`,
		Run: func(cmd *cobra.Command, args []string) {
			client, err := api.DefaultRESTClient()
			if err != nil {
				mmc.Fatal(fmt.Errorf("failed to create gh client: %v", err))
			}

			// The codespaces are printed after the admin:org scope is removed again
			var codespaces []ghapi.GitHubCodespace
			err = withCodespaces(client, orgName, func(_ *api.RESTClient, org string, cs []ghapi.GitHubCodespace) error {
				orgName, codespaces = org, cs
				return nil
			})
			if err != nil {
				mmc.Fatal(err)
			}

			if len(codespaces) == 0 {
				fmt.Printf("No codespaces found for organization %s\n", orgName)
				return
			}

			// Print header with fixed-width formatting to handle emoji alignment
			fmt.Printf("%-25s %-6s %-35s %-25s %-42s %-8s %-5s %s\n",
				"NAME", "GIT", "REPOSITORY", "USER", "MACHINE", "IDLE", "PRE", "LAST USED")

			// Load classroom context once for student name lookups
			classroom, classroomErr := mmc.LoadClassroom()

			// Create a slice to hold codespace data with student names for sorting
			type codespaceWithStudent struct {
				codespace   ghapi.GitHubCodespace
				studentName string
			}

			var codespacesList []codespaceWithStudent

			// Populate the list with student names
			for _, cs := range codespaces {
				var studentName string
				if classroomErr == nil {
					if name, err := classroom.GetRepoName(cs.Owner.Login); err == nil {
						studentName = name
					}
				}
				codespacesList = append(codespacesList, codespaceWithStudent{
					codespace:   cs,
					studentName: studentName,
				})
			}

			// Sort by student name (empty names go to the end)
			sort.Slice(codespacesList, func(i, j int) bool {
				// If one student name is empty and the other isn't, put empty ones at the end
				if codespacesList[i].studentName == "" && codespacesList[j].studentName != "" {
					return false
				}
				if codespacesList[i].studentName != "" && codespacesList[j].studentName == "" {
					return true
				}
				// If both student names are empty, sort by owner (GitHub username)
				if codespacesList[i].studentName == "" && codespacesList[j].studentName == "" {
					return codespacesList[i].codespace.Owner.Login < codespacesList[j].codespace.Owner.Login
				}
				// Both are non-empty, sort alphabetically by student name
				return codespacesList[i].studentName < codespacesList[j].studentName
			})

			for _, item := range codespacesList {
				cs := item.codespace
				studentName := item.studentName

				// Use student name if available, otherwise use GitHub username
				var displayUser string
				if studentName != "" {
					displayUser = studentName
				} else {
					displayUser = cs.Owner.Login
				}

				// Truncate user name if too long
				if len(displayUser) > 24 {
					displayUser = displayUser[:21] + "..."
				}

				// Format machine information with consistent padding
				memoryGB := cs.Machine.MemoryInBytes / (1024 * 1024 * 1024)
				storageGB := cs.Machine.StorageInBytes / (1024 * 1024 * 1024)
				machineInfo := fmt.Sprintf("%2d cores, %2d GB RAM, %2d GB storage (%s)",
					cs.Machine.CPUs, memoryGB, storageGB, cs.Machine.OperatingSystem)

				// Handle nullable PrebuildAvailability
				var availability string
				if cs.Machine.PrebuildAvailability != nil {
					availability = *cs.Machine.PrebuildAvailability
				}
				prebuildInfo := formatPrebuild(cs.Prebuild, availability)

				lastUsed := "Never"
				if cs.LastUsedAt != nil && *cs.LastUsedAt != "" {
					if t, err := time.Parse(time.RFC3339, *cs.LastUsedAt); err == nil {
						lastUsed = t.Format("Mon 2006-01-02 15:04")
					}
				}

				// Truncate long names and repositories for better formatting
				displayName := cs.DisplayName
				if len(displayName) > 24 {
					displayName = displayName[:21] + "..."
				}

				// Strip organization prefix from repository name since all repos belong to the same org
				repoName := cs.Repository.FullName
				if orgPrefix := orgName + "/"; strings.HasPrefix(repoName, orgPrefix) {
					repoName = repoName[len(orgPrefix):]
				}
				if len(repoName) > 34 {
					repoName = repoName[:31] + "..."
				}

				// Format idle timeout
				idleTimeout := fmt.Sprintf("%dm", cs.IdleTimeoutMinutes)

				// Format git status
				gitStatus := formatGitStatus(cs.GitStatus)

				// Add color coding based on state
				var colorStart, colorEnd string
				switch cs.State {
				case "Available":
					colorStart = "\033[32m" // Green
					colorEnd = "\033[0m"    // Reset
				case "Shutdown":
					colorStart = "" // Default terminal color
					colorEnd = ""
				default:
					colorStart = "\033[33m" // Yellow
					colorEnd = "\033[0m"    // Reset
				}

				fmt.Printf("%s%-25s %-6s %-35s %-25s %-42s %-8s %-5s %s%s\n",
					colorStart,
					displayName,
					gitStatus,
					repoName,
					displayUser,
					machineInfo,
					idleTimeout,
					prebuildInfo,
					lastUsed,
					colorEnd,
				)
			}

			fmt.Printf("\nTotal codespaces: %d\n", len(codespaces))
		},
	}

	cmd.Flags().StringVarP(&orgName, "org", "o", "", "Organization name (if not provided, will be detected from classroom metadata or prompted)")

	return cmd
}

func NewCmdCodespacesRm() *cobra.Command {
	var orgName string
	var verbose bool
	var all bool

	cmd := &cobra.Command{
		Use:   "rm",
		Short: "Remove selected codespaces for an organization",
		Long: heredoc.Doc(`
		
			Interactively select and remove codespaces for a specific organization.

			When run within a course folder, only shows the codespaces of the starter
			repository and the student repositories of the course. When run within a
			classroom folder outside of a course, shows the codespaces of all courses of the
			classroom. Otherwise, shows all codespaces of the organization.

			This command will show you all available codespaces and allow you to 
			select which ones to delete. You can select multiple codespaces at once.

			Use the --all flag to automatically delete all non-running codespaces 
			without interactive selection. For safety, --all only deletes codespaces 
			with clean git status (no uncommitted or unpushed changes).

			The organization is looked up from the classroom metadata if it exists, 
			otherwise you will be prompted to select an organization from your available 
			organizations.

			Managing the codespaces of an organization requires the user to be an owner of
			the organization and the gh token to have the admin:org scope. If it does not
			have it, the scope is added, which requires to authenticate in the browser, and
			removed again afterwards without any interaction, even if the command fails or
			is interrupted.`),
		Example: `$ gh mmc codespaces rm
$ gh mmc codespaces rm --org my-org
$ gh mmc codespaces rm --all
$ gh mmc codespaces rm --org my-org --all`,
		Run: func(cmd *cobra.Command, args []string) {
			client, err := api.DefaultRESTClient()
			if err != nil {
				mmc.Fatal(fmt.Errorf("failed to create gh client: %v", err))
			}

			// The codespaces are deleted within the same admin:org scope they are listed with
			err = withCodespaces(client, orgName, func(client *api.RESTClient, orgName string, codespaces []ghapi.GitHubCodespace) error {
				return removeCodespaces(client, orgName, codespaces, all, verbose)
			})
			if err != nil {
				mmc.Fatal(err)
			}
		},
	}

	cmd.Flags().StringVarP(&orgName, "org", "o", "", "Organization name (if not provided, will be detected from classroom metadata or prompted)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Enable verbose error output")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Delete all clean non-running codespaces (excludes those with uncommitted/unpushed changes)")

	return cmd
}

// removeCodespaces lets the user select codespaces of the organization, or selects all clean non-running ones, and
// deletes them after confirmation
func removeCodespaces(client *api.RESTClient, orgName string, codespaces []ghapi.GitHubCodespace, all, verbose bool) error {
	if len(codespaces) == 0 {
		fmt.Printf("No codespaces found for organization %s\n", orgName)
		return nil
	}

	// Sort codespaces by student name for consistent ordering
	classroom, classroomErr := mmc.LoadClassroom()

	// Create a slice to hold codespace data with student names for sorting
	type codespaceWithStudent struct {
		codespace   ghapi.GitHubCodespace
		studentName string
	}

	var codespacesList []codespaceWithStudent

	// Populate the list with student names
	for _, cs := range codespaces {
		var studentName string
		if classroomErr == nil {
			if name, err := classroom.GetRepoName(cs.Owner.Login); err == nil {
				studentName = name
			}
		}
		codespacesList = append(codespacesList, codespaceWithStudent{
			codespace:   cs,
			studentName: studentName,
		})
	}

	// Sort by student name (empty names go to the end)
	sort.Slice(codespacesList, func(i, j int) bool {
		// If one student name is empty and the other isn't, put empty ones at the end
		if codespacesList[i].studentName == "" && codespacesList[j].studentName != "" {
			return false
		}
		if codespacesList[i].studentName != "" && codespacesList[j].studentName == "" {
			return true
		}
		// If both student names are empty, sort by owner (GitHub username)
		if codespacesList[i].studentName == "" && codespacesList[j].studentName == "" {
			return codespacesList[i].codespace.Owner.Login < codespacesList[j].codespace.Owner.Login
		}
		// Both are non-empty, sort alphabetically by student name
		return codespacesList[i].studentName < codespacesList[j].studentName
	})

	// Extract sorted codespaces back to the original slice
	codespaces = make([]ghapi.GitHubCodespace, len(codespacesList))
	for i, item := range codespacesList {
		codespaces[i] = item.codespace
	}

	var selectedCodespaces []ghapi.GitHubCodespace

	if all {
		// Filter non-running codespaces without uncommitted/unpushed changes when using --all flag
		var filteredCount int
		for _, cs := range codespaces {
			if cs.State != "Available" && !cs.GitStatus.HasUncommittedChanges && !cs.GitStatus.HasUnpushedChanges {
				selectedCodespaces = append(selectedCodespaces, cs)
			} else if cs.State != "Available" {
				filteredCount++ // Count filtered out non-running codespaces
			}
		}

		if len(selectedCodespaces) == 0 {
			if filteredCount > 0 {
				fmt.Printf("No clean non-running codespaces found to delete.\n")
				fmt.Printf("Found %d non-running codespace(s) with uncommitted or unpushed changes (skipped for safety).\n", filteredCount)
			} else {
				fmt.Println("No non-running codespaces found to delete.")
			}
			return nil
		}

		fmt.Printf("Found %d clean non-running codespace(s) to delete with --all flag:\n", len(selectedCodespaces))
		if filteredCount > 0 {
			fmt.Printf("(Skipped %d non-running codespace(s) with uncommitted or unpushed changes)\n", filteredCount)
		}
		fmt.Println()

		// Display in table format similar to interactive selection
		displayCodespacesTable(selectedCodespaces, orgName)
	} else {
		// Prompt user to select codespaces to delete
		var err error

		// Create getUserDisplayName callback function
		getUserDisplayName := func(githubUsername string) string {
			if classroomErr == nil {
				if studentName, err := classroom.GetRepoName(githubUsername); err == nil && studentName != "" {
					return studentName
				}
			}
			return githubUsername
		}

		selectedCodespaces, err = ghapi.PromptForCodespaceSelection(codespaces, orgName, getUserDisplayName)
		if err != nil {
			return fmt.Errorf("failed to select codespaces: %v", err)
		}

		if len(selectedCodespaces) == 0 {
			fmt.Println("No codespaces selected for deletion.")
			return nil
		}
	}

	// Delete selected codespaces
	err := deleteSelectedCodespaces(client, orgName, selectedCodespaces, verbose)
	if err != nil {
		return fmt.Errorf("failed to delete selected codespaces: %v", err)
	}

	return nil
}

// withCodespaces runs fn with the organization and its codespaces. The organization is the one given, the one of the
// classroom or selected by the user. Within a course, only the codespaces of the starter repository and the student
// repositories of the course are passed, within a classroom outside of a course the ones of all its courses.
// Listing and deleting the codespaces of an organization requires the user to be an owner of the organization and the
// gh token to have the admin:org scope. If it does not have it, the scope is added before running fn and removed again
// afterwards, see ghapi.WithScope.
func withCodespaces(client *api.RESTClient, orgName string, fn func(client *api.RESTClient, orgName string, codespaces []ghapi.GitHubCodespace) error) error {
	if orgName == "" {
		c, err := mmc.LoadClassroom()
		if err != nil {
			if !errors.Is(err, mmc.ErrClassroomNotFound) {
				return err
			}
			org, err := ghapi.PromptForOrganization(client)
			if err != nil {
				return fmt.Errorf("failed to select organization: %v", err)
			}
			orgName = org.Login
		} else {
			orgName = c.Organization.Login
		}
	}

	// Check the role first, so that the admin:org scope is only requested if the codespaces can be managed
	role, err := ghapi.GetOrganizationRole(client, orgName)
	if err != nil {
		return fmt.Errorf("failed to get the role in organization %s: %v", orgName, err)
	}
	if role != "admin" {
		return fmt.Errorf("only owners of organization %s can manage its codespaces", orgName)
	}

	repositories, scope := scopeRepositories(orgName)

	_, err = ghapi.WithScope(client, "admin:org", func(client *api.RESTClient) error {
		fmt.Printf("Fetching codespaces for organization: %s", orgName)

		codespaces, err := ghapi.GetCodespacesForOrg(client, orgName)
		if err != nil {
			return fmt.Errorf("failed to get codespaces: %v", err)
		}

		if repositories != nil {
			fmt.Printf(" (filtered by %s)", scope)
			filtered := []ghapi.GitHubCodespace{}
			for _, cs := range codespaces {
				if repositories[strings.ToLower(cs.Repository.FullName)] {
					filtered = append(filtered, cs)
				}
			}
			codespaces = filtered
		}
		fmt.Print("\n\n")

		return fn(client, orgName, codespaces)
	})

	return err
}

// scopeRepositories returns the lowercase full names of the repositories whose codespaces are shown, and a
// description of that scope. Within a course, these are the starter repository and the student repositories of the
// course, within a classroom outside of a course the ones of all its courses. Outside of a classroom, or for another
// organization than the one of the classroom, it returns nil to show all codespaces of the organization.
func scopeRepositories(orgName string) (map[string]bool, string) {
	c, err := mmc.LoadClassroom()
	if err != nil {
		if !errors.Is(err, mmc.ErrClassroomNotFound) {
			mmc.Fatal(err)
		}
		return nil, ""
	}
	if !strings.EqualFold(orgName, c.Organization.Login) {
		return nil, ""
	}

	repositories := make(map[string]bool)
	addCourse := func(course string, starterURL string) {
		if fullName, err := ghapi.FullNameFromURL(starterURL); err == nil {
			repositories[strings.ToLower(fullName)] = true
		}
		for _, s := range c.Students {
			name := mmc.StudentRepositoryName(c.Classroom.Name, course, s.GithubUser)
			repositories[strings.ToLower(c.Organization.Login+"/"+name)] = true
		}
	}

	if _, err := mmc.FindCourseFolder(); err == nil {
		crs, err := mmc.LoadCourse()
		if err != nil {
			mmc.Fatal(err)
		}
		addCourse(crs.Name, crs.StarterRepository)
		return repositories, "course " + crs.Name
	}

	classroomFolder, err := mmc.FindClassroomFolder()
	if err != nil {
		mmc.Fatal(err)
	}
	courses, err := mmc.ListCourses(classroomFolder)
	if err != nil {
		mmc.Fatal(err)
	}
	for _, crs := range courses {
		addCourse(crs.Name, crs.StarterRepository)
	}
	return repositories, "classroom " + c.Classroom.Name
}

// deleteCodespace deletes a single codespace by name using the organization endpoint
func deleteCodespace(client *api.RESTClient, orgName, username, codespaceName string, verbose bool) error {
	// Use the organization codespace deletion endpoint
	endpoint := fmt.Sprintf("orgs/%s/members/%s/codespaces/%s", orgName, username, codespaceName)

	if verbose {
		fmt.Printf("DELETE %s\n", endpoint)
	}

	err := client.Delete(endpoint, nil)
	if err != nil {
		return fmt.Errorf("failed to delete codespace %s: %v", codespaceName, err)
	}

	return nil
}

// formatPrebuild formats prebuild availability information
func formatPrebuild(available bool, availability string) string {
	if available {
		return "✓"
	}

	switch availability {
	case "available":
		return "✓"
	case "in_progress":
		return "⏳"
	case "not_available":
		return "✗"
	default:
		return ""
	}
}

// formatGitStatus formats git status information for display
func formatGitStatus(gitStatus ghapi.GitHubCodespaceGitStatus) string {
	var status []string

	if gitStatus.HasUncommittedChanges {
		status = append(status, "U") // Uncommitted
	}
	if gitStatus.HasUnpushedChanges {
		status = append(status, "P") // Unpushed
	}

	if len(status) == 0 {
		return "✓" // Clean
	}

	return strings.Join(status, ",")
}

// deleteSelectedCodespaces deletes the specified codespaces
func deleteSelectedCodespaces(client *api.RESTClient, orgName string, codespaces []ghapi.GitHubCodespace, verbose bool) error {
	fmt.Printf("You selected %d codespace(s) for deletion.\n", len(codespaces))

	// Ask for confirmation
	fmt.Print("\nAre you sure you want to delete these codespaces? (y/N): ")
	var response string
	_, err := fmt.Scanln(&response)
	if err != nil {
		// Handle input error (e.g., EOF, interrupted input)
		fmt.Println("\nDeletion cancelled.")
		return nil
	}

	if strings.ToLower(response) != "y" && strings.ToLower(response) != "yes" {
		fmt.Println("Deletion cancelled.")
		return nil
	}

	// Delete each selected codespace
	fmt.Println("\nDeleting selected codespaces...")
	successCount := 0

	for _, cs := range codespaces {
		if verbose {
			fmt.Printf("Deleting codespace %s (%s)...\n", cs.DisplayName, cs.Name)
		}

		err := deleteCodespace(client, orgName, cs.Owner.Login, cs.Name, verbose)
		if err != nil {
			fmt.Printf("Failed to delete codespace %s: %v\n", cs.DisplayName, err)
			continue
		}

		successCount++
		if verbose {
			fmt.Printf("Successfully deleted codespace %s\n", cs.DisplayName)
		}
	}

	fmt.Printf("Deletion complete. Successfully deleted %d of %d codespaces.\n", successCount, len(codespaces))
	return nil
}

// displayCodespacesTable displays codespaces in a formatted table similar to the interactive selection
func displayCodespacesTable(codespaces []ghapi.GitHubCodespace, orgName string) {
	if len(codespaces) == 0 {
		return
	}

	// Load classroom context once for student name lookups
	classroom, classroomErr := mmc.LoadClassroom()

	// Calculate column widths for table alignment
	maxNameWidth := len("NAME")       // Start with header width
	maxRepoWidth := len("REPOSITORY") // Start with header width
	maxUserWidth := len("USER")       // Start with header width

	for _, cs := range codespaces {
		if len(cs.DisplayName) > maxNameWidth {
			maxNameWidth = len(cs.DisplayName)
		}

		// Strip organization prefix for width calculation
		repoDisplayName := cs.Repository.FullName
		if orgPrefix := orgName + "/"; strings.HasPrefix(repoDisplayName, orgPrefix) {
			repoDisplayName = repoDisplayName[len(orgPrefix):]
		}
		if len(repoDisplayName) > maxRepoWidth {
			maxRepoWidth = len(repoDisplayName)
		}

		// Check user display name length (student name or GitHub username)
		var displayUser string
		if classroomErr == nil {
			if name, err := classroom.GetRepoName(cs.Owner.Login); err == nil {
				displayUser = name
			}
		}
		if displayUser == "" {
			displayUser = cs.Owner.Login
		}
		if len(displayUser) > maxUserWidth {
			maxUserWidth = len(displayUser)
		}
	}

	// Print table header
	fmt.Printf("%-*s  %-6s  %-*s  %-*s  %-8s  %-5s  %s\n",
		maxNameWidth, "NAME",
		"GIT",
		maxRepoWidth, "REPOSITORY",
		maxUserWidth, "USER",
		"IDLE",
		"PRE",
		"LAST USED")

	// Print separator line
	fmt.Printf("%s  %s  %s  %s  %s  %s  %s\n",
		strings.Repeat("-", maxNameWidth),
		strings.Repeat("-", 6),
		strings.Repeat("-", maxRepoWidth),
		strings.Repeat("-", maxUserWidth),
		strings.Repeat("-", 8),
		strings.Repeat("-", 5),
		strings.Repeat("-", 19)) // Length of "Mon 2006-01-02 15:04"	// Print each codespace row
	for _, cs := range codespaces {
		// Get user display name (student name if available, otherwise GitHub username)
		var displayUser string
		if classroomErr == nil {
			if name, err := classroom.GetRepoName(cs.Owner.Login); err == nil {
				displayUser = name
			}
		}
		if displayUser == "" {
			displayUser = cs.Owner.Login
		}

		// Format last used time
		lastUsed := "Never"
		if cs.LastUsedAt != nil && *cs.LastUsedAt != "" {
			if t, err := time.Parse(time.RFC3339, *cs.LastUsedAt); err == nil {
				lastUsed = t.Format("Mon 2006-01-02 15:04")
			}
		}

		// Format idle timeout
		idleTimeout := fmt.Sprintf("%dm", cs.IdleTimeoutMinutes)

		// Format git status
		gitStatus := formatGitStatus(cs.GitStatus)

		// Strip organization prefix from repository name
		repoDisplayName := cs.Repository.FullName
		if orgPrefix := orgName + "/"; strings.HasPrefix(repoDisplayName, orgPrefix) {
			repoDisplayName = repoDisplayName[len(orgPrefix):]
		}

		// Handle nullable PrebuildAvailability
		var availability string
		if cs.Machine.PrebuildAvailability != nil {
			availability = *cs.Machine.PrebuildAvailability
		}
		prebuildInfo := formatPrebuild(cs.Prebuild, availability)

		// Print formatted row
		fmt.Printf("%-*s  %-6s  %-*s  %-*s  %-8s  %-5s  %s\n",
			maxNameWidth, cs.DisplayName,
			gitStatus,
			maxRepoWidth, repoDisplayName,
			maxUserWidth, displayUser,
			idleTimeout,
			prebuildInfo,
			lastUsed)
	}
	fmt.Println() // Add blank line after table
}
