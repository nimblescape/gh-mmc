package root

import (
	"github.com/cli/cli/v2/pkg/cmdutil"
	"github.com/majikmate/gh-mmc/cmd/check"
	"github.com/majikmate/gh-mmc/cmd/codespaces"
	"github.com/majikmate/gh-mmc/cmd/deletion"
	"github.com/majikmate/gh-mmc/cmd/initialize"
	"github.com/majikmate/gh-mmc/cmd/pull"
	"github.com/majikmate/gh-mmc/pkg/ghapi"
	"github.com/majikmate/gh-mmc/pkg/mmc"
	"github.com/spf13/cobra"
)

func NewRootCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mmc <command>",
		Short: "\nAn opinionated CLI to manage the student repositories of classes in a GitHub organization",
		// No command runs with an elevated gh token that a killed run left behind, or without gh being logged in
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if !needsAuth(cmd) {
				return
			}
			if err := ghapi.EnsureAuth(); err != nil {
				mmc.Fatal(err)
			}
		},
	}

	cmd.AddCommand(initialize.NewCmdInit(f))
	cmd.AddCommand(pull.NewCmdPull(f))
	cmd.AddCommand(check.NewCmdCheck(f))
	cmd.AddCommand(codespaces.NewCmdCodespaces(f))
	cmd.AddCommand(deletion.NewCmdClean(f))
	cmd.AddCommand(deletion.NewCmdPurge(f))

	return cmd
}

// needsAuth tells whether the command works with gh. The commands that cobra adds to complete the command line at
// every Tab, to print the completion script and to print help do not, so they neither ask gh for its token nor start
// a login in the browser.
func needsAuth(cmd *cobra.Command) bool {
	for c := cmd; c.HasParent(); c = c.Parent() {
		if c.Parent() != c.Root() {
			continue
		}
		switch c.Name() {
		case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd, "completion", "help":
			return false
		}
	}
	return true
}
