package pull

import (
	"strings"
	"testing"

	"github.com/majikmate/gh-mmc/pkg/ghapi"
)

const (
	testStarterURL  = "https://github.com/org/classroom-course"
	testTemplateURL = "https://github.com/templates/module"
)

func TestCheckStarter(t *testing.T) {
	fromTemplate := ghapi.GithubRepository{TemplateRepository: &ghapi.GithubRepository{FullName: "Templates/Module"}}
	fromOther := ghapi.GithubRepository{TemplateRepository: &ghapi.GithubRepository{FullName: "templates/other"}}
	withoutTemplate := ghapi.GithubRepository{}

	tests := []struct {
		name             string
		starter          ghapi.GithubRepository
		starterExists    bool
		templateFullName string
		wantErr          string
	}{
		{"template, starter missing", ghapi.GithubRepository{}, false, "templates/module", ""},
		{"template, starter from the template", fromTemplate, true, "templates/module", ""},
		{"template, starter from another template", fromOther, true, "templates/module", "was not created from"},
		{"template, starter without template", withoutTemplate, true, "templates/module", "was not created from"},
		{"no template, starter exists", withoutTemplate, true, "", ""},
		{"no template, starter from a template", fromOther, true, "", ""},
		{"no template, starter missing", ghapi.GithubRepository{}, false, "", "has no template repository"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			templateURL := ""
			if tt.templateFullName != "" {
				templateURL = testTemplateURL
			}
			err := checkStarter(tt.starter, tt.starterExists, testStarterURL, templateURL, tt.templateFullName, "course")
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("checkStarter() = %v, want no error", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("checkStarter() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}
