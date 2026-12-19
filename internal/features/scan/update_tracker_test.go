package scan

import (
	"runtime"
	"testing"
)

func TestUpdateTracker_HoldsUntilWriterExits(t *testing.T) {
	tr := NewUpdateTracker()
	key := NewDocumentKey("p", "CORE.md", EnvironmentWindows)
	gen := tr.Generation(key)
	if tr.Held(key) || !tr.Stable(key, gen) {
		t.Fatal("fresh key should be free and stable")
	}

	exited := make(chan struct{})
	release := tr.BeginWrite(key)
	if !tr.Held(key) || tr.Stable(key, gen) {
		t.Fatal("key should be held while writing")
	}
	release(exited)
	release(nil)
	if !tr.Held(key) {
		t.Fatal("key released before the writer exited")
	}
	close(exited)
	for tr.Held(key) {
		runtime.Gosched()
	}
	if tr.Stable(key, gen) {
		t.Fatal("a scan that read before the write must not be stable")
	}
	if !tr.Stable(key, tr.Generation(key)) {
		t.Fatal("a scan that read after the write should be stable")
	}
}

func TestDropUnstableUpserts_KeepsRowsWrittenDuringScan(t *testing.T) {
	tr := NewUpdateTracker()
	changed := NewDocumentKey("p", "A.md", EnvironmentWindows)
	stable := NewDocumentKey("p", "B.md", EnvironmentWindows)
	gA, gB := tr.Generation(changed), tr.Generation(stable)
	tr.BeginWrite(changed)(nil)

	commit := RootCommit{UpsertProjects: []ProjectCommit{{
		ID: "p",
		Worktrees: []WorktreeCommit{{UpsertDocuments: []UpsertDocumentInput{
			{RelativePath: "A.md", ClearPending: true},
			{RelativePath: "B.md"},
		}}},
	}}}
	dropUnstableUpserts(&commit, []upsertGuard{
		{projectIndex: 0, relativePath: "A.md", key: changed, gen: gA},
		{projectIndex: 0, relativePath: "B.md", key: stable, gen: gB},
	}, tr)
	docs := commit.UpsertProjects[0].Worktrees[0].UpsertDocuments
	if len(docs) != 1 || docs[0].RelativePath != "B.md" {
		t.Fatalf("upserts = %+v, want only B.md", docs)
	}
}
