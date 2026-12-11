package ghapi

import "testing"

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
		want      any
	}{
		{"current organization", 2, "The School (school)"},
		{"new classroom", 0, nil},
		{"organization the user left", 3, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prompt := organizationSelect("Select:", organizations, tt.currentId)

			if prompt.Default != tt.want {
				t.Errorf("default = %v, want %v", prompt.Default, tt.want)
			}
			if len(prompt.Options) != len(organizations) {
				t.Errorf("options = %v, want all organizations", prompt.Options)
			}
		})
	}
}
