package launcher

import "testing"

func TestProjectsDisplayPathNeverShowsAFullHomePath(t *testing.T) {
	cases := []struct {
		name, dir, home, want string
	}{
		{"home", "/home/ada/.factory/projects", "/home/ada", "~/.factory/projects"},
		{"home itself", "/home/ada", "/home/ada", "~"},
		{"outside home", "/srv/work/projects", "/home/ada", "projects"},
		{"no home known", "/home/ada/.factory/projects", "", "projects"},
		{"prefix sibling", "/home/ada-old/projects", "/home/ada", "projects"},
	}
	for _, tc := range cases {
		if got := projectsDisplayPath(tc.dir, tc.home); got != tc.want {
			t.Errorf("%s: projectsDisplayPath(%q, %q) = %q, want %q", tc.name, tc.dir, tc.home, got, tc.want)
		}
	}
}
