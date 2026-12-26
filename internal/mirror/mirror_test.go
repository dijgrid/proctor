package mirror

import "testing"

func TestAddresses(t *testing.T) {
	for url, want := range map[string]struct {
		display string
		github  bool
	}{
		"https://github.com/me/demo.git":            {"github.com/me/demo", true},
		"https://user:secret@github.com/me/demo":    {"github.com/me/demo", true},
		"https://ghp_secret@github.com/me/demo.git": {"github.com/me/demo", true},
		"git@github.com:me/demo.git":                {"github.com/me/demo", true},
		"git@github-work:me/demo.git":               {"github-work/me/demo", true},
		"ssh://git@github.com:22/me/demo.git":       {"github.com/me/demo", true},
		"https://gitlab.com/github/demo.git":        {"gitlab.com/github/demo", false},
		"/home/me/github/demo.git":                  {"/home/me/github/demo.git", false},
		`C:\github\demo.git`:                        {`C:\github\demo.git`, false},
		"C:/github/demo.git":                        {"C:/github/demo.git", false},
	} {
		if got := Display(url); got != want.display {
			t.Errorf("Display(%q) = %q; want %q", url, got, want.display)
		}
		if got := IsGitHub(url); got != want.github {
			t.Errorf("IsGitHub(%q) = %v", url, got)
		}
	}
}
