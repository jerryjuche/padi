package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newBareCache creates a bare cache repository owned by g for repo and points
// its HEAD at the given branch.
func newBareCache(t *testing.T, g *Git, repo, branch string) {
	t.Helper()
	cache := g.cachePath(repo)
	if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mustRun(t, ctx, filepath.Dir(cache), "init", "--bare", "--quiet", cache)
	mustRun(t, ctx, g.CacheDir, "-C", cache, "symbolic-ref", "HEAD", "refs/heads/"+branch)
}

func TestDefaultBranchFollowsCacheHead(t *testing.T) {
	cases := []struct {
		name   string
		repo   string
		branch string
	}{
		{name: "main repo", repo: "owner/main-repo", branch: "main"},
		{name: "master repo", repo: "owner/master-repo", branch: "master"},
		{name: "nested trunk", repo: "owner/trunk-repo", branch: "release/2026"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			g := &Git{
				CacheDir:      filepath.Join(root, "cache"),
				WorkspacesDir: filepath.Join(root, "workspaces"),
			}
			newBareCache(t, g, tc.repo, tc.branch)

			got, err := g.DefaultBranch(context.Background(), tc.repo)
			if err != nil {
				t.Fatalf("default branch: %v", err)
			}
			if got != tc.branch {
				t.Fatalf("default branch=%q want %q", got, tc.branch)
			}
		})
	}
}

func TestDefaultBranchRejectsDetachedAndMissingCache(t *testing.T) {
	root := t.TempDir()
	g := &Git{CacheDir: filepath.Join(root, "cache")}
	if _, err := g.DefaultBranch(context.Background(), "owner/absent"); err == nil {
		t.Fatal("missing cache must not guess a default branch")
	}

	const repo = "owner/detached-repo"
	newBareCache(t, g, repo, "main")
	// A detached HEAD is a raw object id, not a symbolic ref.
	head := filepath.Join(g.cachePath(repo), "HEAD")
	if err := os.WriteFile(head, []byte(strings.Repeat("a", 40)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DefaultBranch(context.Background(), repo); err == nil {
		t.Fatal("detached HEAD must not guess a default branch")
	}
}
