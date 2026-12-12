package ghapi

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/nimblescape/prompt"
)

// TestOrganizationSelectPreselectsCurrent checks that the prompt starts at the current organization of a classroom, so
// that running gh mmc init again does not move the classroom and invite its students to another organization
func TestOrganizationSelectPreselectsCurrent(t *testing.T) {
	organizations := []GitHubOrganization{
		{Id: 1, Login: "templates"},
		{Id: 2, Login: "school", Name: "The School"},
	}

	tests := []struct {
		name      string
		currentId int
		want      []int
	}{
		{"current organization", 2, []int{1}},
		{"new classroom", 0, nil},
		{"organization the user left", 3, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list := organizationList("Select:", organizations, tt.currentId)

			if !slices.Equal(list.Default, tt.want) {
				t.Errorf("default = %v, want %v", list.Default, tt.want)
			}
			if !slices.Equal(list.Options, []string{"templates", "The School (school)"}) {
				t.Errorf("options = %v, want all organizations", list.Options)
			}
		})
	}
}

// TestCancelled checks that a prompt that ends without an answer becomes the error of a cancelled operation
func TestCancelled(t *testing.T) {
	if err := cancelled(fmt.Errorf("asking: %w", prompt.ErrCancelled)); err == nil || err.Error() != "operation cancelled by user" {
		t.Errorf("cancelled(ErrCancelled) = %v", err)
	}
	other := errors.New("broken")
	if err := cancelled(other); err != other {
		t.Errorf("cancelled(other) = %v, want it unchanged", err)
	}
}
