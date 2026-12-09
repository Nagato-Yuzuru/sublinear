// Package workspace identifies the git repository a session is working in.
package workspace

import (
	"context"
	"os/exec"
	"path"
	"strings"
)

// Info describes the repository and branch of a working directory. The zero
// value means the directory is not in a git repository.
type Info struct {
	// Repo is the repository's short name, such as "oxc".
	Repo string
	// Branch is the checked-out branch; empty when HEAD is detached.
	Branch string
}

// Detect inspects dir. The repository name comes from the first of: the
// sublinear.repo git config value, the "upstream" remote, the "origin" remote.
// Anything git cannot answer is left empty.
func Detect(ctx context.Context, dir string) Info {
	repo := git(ctx, dir, "config", "--get", "sublinear.repo")
	for _, remote := range []string{"upstream", "origin"} {
		if repo != "" {
			break
		}
		repo = repoName(git(ctx, dir, "remote", "get-url", remote))
	}
	return Info{Repo: repo, Branch: git(ctx, dir, "branch", "--show-current")}
}

// repoName extracts "repo" from remote URLs such as
// "git@host:owner/repo.git" and "https://host/owner/repo".
func repoName(url string) string {
	url = strings.TrimSuffix(strings.TrimRight(url, "/"), ".git")
	if _, after, ok := strings.CutLast(url, ":"); ok {
		url = after
	}
	name := path.Base(url)
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// git returns the trimmed output of a git command, or "" when it fails:
// every question asked here has "not available" as a legitimate answer.
func git(ctx context.Context, dir string, args ...string) string {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
