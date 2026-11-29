package main

import (
	"context"
	"errors"
	"testing"
)

type fakeRepoBranchStore struct {
	branch  string
	getErr  error
	setErr  error
	setRepo string
	setTo   string
}

func (f *fakeRepoBranchStore) GetRepoDefaultBranch(ctx context.Context, fullName string) (string, error) {
	return f.branch, f.getErr
}

func (f *fakeRepoBranchStore) SetRepoDefaultBranch(ctx context.Context, fullName, branch string) error {
	f.setRepo, f.setTo = fullName, branch
	return f.setErr
}

type fakeBranchReader struct {
	branch string
	err    error
}

func (f fakeBranchReader) DefaultBranch(ctx context.Context, repo string) (string, error) {
	return f.branch, f.err
}

// TestResolveBaseBranch covers the order that keeps a master-default repo from
// being asked for a "main" base.
func TestResolveBaseBranch(t *testing.T) {
	const repo = "owner/repo"
	cases := []struct {
		name    string
		store   *fakeRepoBranchStore
		reader  defaultBranchReader
		want    string
		wantSet string
	}{
		{
			name:   "recorded master wins",
			store:  &fakeRepoBranchStore{branch: "master"},
			reader: fakeBranchReader{branch: "main"},
			want:   "master",
		},
		{
			name:    "cache detection is persisted",
			store:   &fakeRepoBranchStore{},
			reader:  fakeBranchReader{branch: "master"},
			want:    "master",
			wantSet: "master",
		},
		{
			name:    "unregistered repo detects from cache",
			store:   &fakeRepoBranchStore{getErr: errors.New("not found")},
			reader:  fakeBranchReader{branch: "trunk"},
			want:    "trunk",
			wantSet: "trunk",
		},
		{
			name:   "no cache falls back to main",
			store:  &fakeRepoBranchStore{getErr: errors.New("not found")},
			reader: fakeBranchReader{err: errors.New("no cache")},
			want:   "main",
		},
		{
			name:   "nil store still reads the cache",
			reader: fakeBranchReader{branch: "master"},
			want:   "master",
		},
		{
			name: "nothing available falls back to main",
			want: "main",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A nil *fakeRepoBranchStore must stay a nil interface so the
			// resolver takes its nil-store path.
			var st repoBranchStore
			if tc.store != nil {
				st = tc.store
			}
			got := resolveBaseBranch(context.Background(), st, tc.reader, repo)
			if got != tc.want {
				t.Fatalf("base=%q want %q", got, tc.want)
			}
			if tc.store != nil {
				if tc.store.setTo != tc.wantSet {
					t.Fatalf("persisted=%q want %q", tc.store.setTo, tc.wantSet)
				}
				if tc.wantSet != "" && tc.store.setRepo != repo {
					t.Fatalf("persisted repo=%q want %q", tc.store.setRepo, repo)
				}
			}
		})
	}
}
