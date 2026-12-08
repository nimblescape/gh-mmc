package root

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cli/cli/v2/pkg/cmd/factory"
	"github.com/spf13/cobra"
)

// stubGh stands in for gh: it is logged in, and every call is appended to the file $STUB_GH_CALLS
const stubGh = `#!/bin/sh
echo "$*" >> "$STUB_GH_CALLS"
case "$1 $2" in
"auth token") echo token ;;
esac
`

// setupStubGh puts the stub gh in place of gh and returns the file that records its calls
func setupStubGh(t *testing.T) (calls string) {
	t.Helper()
	dir := t.TempDir()

	gh := filepath.Join(dir, "gh")
	if err := os.WriteFile(gh, []byte(stubGh), 0o755); err != nil {
		t.Fatal(err)
	}
	calls = filepath.Join(dir, "calls")

	t.Setenv("GH_PATH", gh)
	t.Setenv("STUB_GH_CALLS", calls)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("GH_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("GH_HOST", "github.com")

	return calls
}

func readCalls(t *testing.T, calls string) string {
	t.Helper()
	data, err := os.ReadFile(calls)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// TestCompletionAndHelpDoNotCallGh runs the commands that the shells run at every Tab, that print the completion
// script and that print help: none of them may ask gh for its token or log in
func TestCompletionAndHelpDoNotCallGh(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{cobra.ShellCompRequestCmd, "pul"}, "pull"},
		{[]string{cobra.ShellCompNoDescRequestCmd, "pul"}, "pull"},
		{[]string{cobra.ShellCompRequestCmd, "codespaces", ""}, "list"},
		{[]string{cobra.ShellCompRequestCmd, "pull", "--"}, "--help"},
		{[]string{"completion", "zsh"}, "compdef"},
		{[]string{"completion", "bash"}, "complete"},
		{[]string{"help"}, "Available Commands"},
		{[]string{"help", "pull"}, "Usage:"},
		{[]string{"pull", "--help"}, "Usage:"},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			calls := setupStubGh(t)

			cmd := NewRootCmd(factory.New("test"))
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(tt.args)

			if err := cmd.Execute(); err != nil {
				t.Fatalf("Execute: %v\n%s", err, out.String())
			}
			if !strings.Contains(out.String(), tt.want) {
				t.Errorf("output does not contain %q:\n%s", tt.want, out.String())
			}
			if got := readCalls(t, calls); got != "" {
				t.Errorf("gh was called:\n%s", got)
			}
		})
	}
}

// TestCommandsEnsureAuth checks that every command of gh mmc still makes sure that gh is logged in before it runs
func TestCommandsEnsureAuth(t *testing.T) {
	root := NewRootCmd(factory.New("test"))

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, c := range cmd.Commands() {
			t.Run(c.CommandPath(), func(t *testing.T) {
				calls := setupStubGh(t)

				root.PersistentPreRun(c, nil)

				if got := readCalls(t, calls); !strings.Contains(got, "auth token --hostname github.com") {
					t.Errorf("gh was not asked for its token, calls:\n%s", got)
				}
			})
			walk(c)
		}
	}
	walk(root)
}
