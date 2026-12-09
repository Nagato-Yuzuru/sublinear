package workspace_test

import (
	"os/exec"
	"testing"

	"github.com/Nagato-Yuzuru/sublinear/internal/workspace"
)

func gitRepo(t *testing.T, commands ...[]string) string {
	t.Helper()
	dir := t.TempDir()
	all := append([][]string{{"init", "--quiet", "--initial-branch", "work"}}, commands...)
	for _, args := range all {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestDetect(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		commands [][]string
		want     workspace.Info
	}{
		{
			name:     "origin over ssh",
			commands: [][]string{{"remote", "add", "origin", "git@github.com:me/fork.git"}},
			want:     workspace.Info{Repo: "fork", Branch: "work"},
		},
		{
			name: "upstream outranks origin",
			commands: [][]string{
				{"remote", "add", "origin", "git@github.com:me/fork.git"},
				{"remote", "add", "upstream", "https://github.com/oxc-project/oxc/"},
			},
			want: workspace.Info{Repo: "oxc", Branch: "work"},
		},
		{
			name: "git config outranks remotes",
			commands: [][]string{
				{"remote", "add", "origin", "git@github.com:me/fork.git"},
				{"config", "sublinear.repo", "ruff-ty"},
			},
			want: workspace.Info{Repo: "ruff-ty", Branch: "work"},
		},
		{
			name: "no remote",
			want: workspace.Info{Branch: "work"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := workspace.Detect(t.Context(), gitRepo(t, tc.commands...)); got != tc.want {
				t.Errorf("Detect = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDetectOutsideRepository(t *testing.T) {
	t.Parallel()

	if got := workspace.Detect(t.Context(), t.TempDir()); got != (workspace.Info{}) {
		t.Errorf("Detect = %+v, want the zero value", got)
	}
}
