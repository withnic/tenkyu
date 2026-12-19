//go:build windows

package task

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tenkyu/internal/features/project"
)

func TestTTASK01_RevisionResendAndSameLabelPositions(t *testing.T) {
	ctx := context.Background()
	f := newToggleFixture(t, nil)
	initial := []byte("# Plan\r\n\r\n- [ ] same\r\n- [ ] same\r\n- [x] done\r\n")
	docID, doc := f.addDocument("CORE.md", initial)
	firstSame := taskOffsetByIndex(t, doc, 0)
	secondSame := taskOffsetByIndex(t, doc, 1)
	doneTask := taskOffsetByIndex(t, doc, 2)

	req := ToggleRequest{DocumentID: docID, Revision: doc.Revision, MarkerOffset: secondSame, Done: true}
	res, err := f.svc.ToggleTask(ctx, req)
	if err != nil {
		t.Fatalf("first toggle: %v", err)
	}
	if !res.Changed || res.Revision == doc.Revision || !res.Done || res.MarkerOffset != secondSame {
		t.Fatalf("unexpected result %+v", res)
	}
	afterFirst := f.readFile("CORE.md")
	assertSingleByteChange(t, initial, afterFirst, secondSame, 'x')
	if done, ok := f.indexedTask(docID, secondSame); !ok || !done {
		t.Fatalf("indexed second task done=%v ok=%v, want done", done, ok)
	}
	if done, ok := f.indexedTask(docID, firstSame); !ok || done {
		t.Fatalf("indexed first task done=%v ok=%v, want undone", done, ok)
	}
	if f.pendingCount() != 0 {
		t.Fatal("pending_updates not cleared after commit")
	}
	f.assertFTSIntact()
	if f.writer.writes != 1 || f.writer.calls != 1 {
		t.Fatalf("writes=%d calls=%d after first toggle, want 1/1", f.writer.writes, f.writer.calls)
	}

	t.Run("resend after success is conflict without writing", func(t *testing.T) {
		before := f.snapshot()
		_, err := f.svc.ToggleTask(ctx, req)
		assertConflict(t, err, "")
		if f.writer.writes != 1 || f.writer.calls != 1 {
			t.Fatalf("writes=%d calls=%d after resend, want unchanged 1/1", f.writer.writes, f.writer.calls)
		}
		if !bytes.Equal(f.readFile("CORE.md"), afterFirst) {
			t.Fatal("source changed by resend")
		}
		if f.snapshot() != before {
			t.Fatal("DB changed by resend")
		}
	})

	t.Run("stale revision for another position is conflict", func(t *testing.T) {
		before := f.snapshot()
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: doc.Revision, MarkerOffset: firstSame, Done: true})
		assertConflict(t, err, "")
		if f.writer.calls != 1 || f.snapshot() != before || !bytes.Equal(f.readFile("CORE.md"), afterFirst) {
			t.Fatal("stale revision reached writer or changed state")
		}
	})

	t.Run("same label at the other position toggles only that marker", func(t *testing.T) {
		res2, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: res.Revision, MarkerOffset: firstSame, Done: true})
		if err != nil {
			t.Fatalf("toggle first same: %v", err)
		}
		assertSingleByteChange(t, afterFirst, f.readFile("CORE.md"), firstSame, 'x')
		res = res2
		if f.writer.writes != 2 {
			t.Fatalf("writes=%d, want 2", f.writer.writes)
		}
	})

	t.Run("desired value already present succeeds without writing", func(t *testing.T) {
		beforeBytes := f.readFile("CORE.md")
		beforeInfo, err := os.Stat(f.path("CORE.md"))
		if err != nil {
			t.Fatal(err)
		}
		beforeDB := f.snapshot()
		writes := f.writer.writes
		noop, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: res.Revision, MarkerOffset: doneTask, Done: true})
		if err != nil {
			t.Fatalf("no-op toggle: %v", err)
		}
		if noop.Changed || noop.Revision != res.Revision {
			t.Fatalf("no-op result %+v, want unchanged revision %s", noop, res.Revision)
		}
		afterInfo, err := os.Stat(f.path("CORE.md"))
		if err != nil {
			t.Fatal(err)
		}
		if f.writer.writes != writes || !bytes.Equal(beforeBytes, f.readFile("CORE.md")) || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
			t.Fatal("no-op toggle wrote the source")
		}
		if f.snapshot() != beforeDB {
			t.Fatal("no-op toggle changed DB")
		}
	})

	t.Run("offset that is not an indexed marker is conflict", func(t *testing.T) {
		calls := f.writer.calls
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: res.Revision, MarkerOffset: firstSame + 3, Done: true})
		assertConflict(t, err, "")
		if f.writer.calls != calls {
			t.Fatal("non-marker offset reached writer")
		}
	})

	t.Run("source edited outside the index is conflict and keeps external bytes", func(t *testing.T) {
		external := bytes.Replace(f.readFile("CORE.md"), []byte("done"), []byte("DONE"), 1)
		if err := os.WriteFile(f.path("CORE.md"), external, 0o600); err != nil {
			t.Fatal(err)
		}
		beforeDB := f.snapshot()
		writes := f.writer.writes
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: res.Revision, MarkerOffset: firstSame, Done: false})
		assertConflict(t, err, "")
		if f.writer.writes != writes || !bytes.Equal(f.readFile("CORE.md"), external) {
			t.Fatal("source overwritten despite revision mismatch")
		}
		if f.snapshot() != beforeDB || f.pendingCount() != 0 {
			t.Fatal("DB or pending_updates changed by rejected write")
		}
	})

	t.Run("pending document is rejected with update_pending_reconcile", func(t *testing.T) {
		f.exec(`INSERT INTO pending_updates (document_id) VALUES (?)`, docID)
		defer f.exec(`DELETE FROM pending_updates WHERE document_id = ?`, docID)
		calls := f.writer.calls
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: res.Revision, MarkerOffset: firstSame, Done: false})
		assertConflict(t, err, ConflictUpdatePendingReconcile)
		if f.writer.calls != calls {
			t.Fatal("pending document reached writer")
		}
	})

	t.Run("malformed and unknown requests", func(t *testing.T) {
		calls := f.writer.calls
		for _, bad := range []ToggleRequest{
			{DocumentID: 0, Revision: res.Revision, MarkerOffset: firstSame},
			{DocumentID: docID, Revision: "zz", MarkerOffset: firstSame},
			{DocumentID: docID, Revision: res.Revision, MarkerOffset: -1},
		} {
			if _, err := f.svc.ToggleTask(ctx, bad); !errors.Is(err, ErrInvalidToggle) {
				t.Fatalf("request %+v err=%v, want ErrInvalidToggle", bad, err)
			}
		}
		if _, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID + 100, Revision: res.Revision}); !errors.Is(err, ErrDocumentNotFound) {
			t.Fatalf("unknown document err=%v, want ErrDocumentNotFound", err)
		}
		if f.writer.calls != calls {
			t.Fatal("invalid request reached writer")
		}
	})
}

func TestTTASK03_SecurityRejectionsKeepSourceAndACL(t *testing.T) {
	ctx := context.Background()

	t.Run("competing writer", func(t *testing.T) {
		f := newToggleFixture(t, nil)
		initial := []byte("- [ ] busy\n")
		docID, doc := f.addDocument("CORE.md", initial)
		wantACL := applyProtectedDACL(t, f.path("CORE.md"))
		before := f.snapshot()
		h := openWriterHandle(t, f.path("CORE.md"))
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: doc.Revision, MarkerOffset: taskOffsetByIndex(t, doc, 0), Done: true})
		closeTestHandle(h)
		assertConflict(t, err, "")
		assertUntouched(t, f, "CORE.md", initial, wantACL, before)
	})

	t.Run("parent directory swap", func(t *testing.T) {
		f := newToggleFixture(t, nil)
		initial := []byte("- [ ] swap\n")
		docID, doc := f.addDocument("docs/spec.md", initial)
		docsDir := filepath.Join(f.projDir, "docs")
		swapped := filepath.Join(f.projDir, "swapped")
		moved := filepath.Join(f.projDir, "docs-old")
		if err := os.MkdirAll(swapped, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(swapped, "spec.md"), initial, 0o600); err != nil {
			t.Fatal(err)
		}
		wantACL := applyProtectedDACL(t, f.path("docs/spec.md"))
		wantSwapACL := applyProtectedDACL(t, filepath.Join(swapped, "spec.md"))
		before := f.snapshot()
		f.beforeTargetOpen = func() error {
			if err := os.Rename(docsDir, moved); err != nil {
				return err
			}
			return os.Rename(swapped, docsDir)
		}
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: doc.Revision, MarkerOffset: taskOffsetByIndex(t, doc, 0), Done: true})
		assertPermission(t, err, project.EditReasonBoundaryCheckFailed)
		if f.writer.writes != 0 {
			t.Fatal("swapped parent was written")
		}
		movedPath := filepath.Join(moved, "spec.md")
		if got, _ := os.ReadFile(movedPath); !bytes.Equal(got, initial) || readDACL(t, movedPath) != wantACL {
			t.Fatal("original file or ACL changed after parent swap")
		}
		if got := f.readFile("docs/spec.md"); !bytes.Equal(got, initial) || readDACL(t, f.path("docs/spec.md")) != wantSwapACL {
			t.Fatal("swapped-in file or ACL changed")
		}
		if f.snapshot() != before || f.pendingCount() != 0 {
			t.Fatal("DB changed after parent swap")
		}
	})

	t.Run("multiple hard links", func(t *testing.T) {
		f := newToggleFixture(t, nil)
		initial := []byte("- [ ] linked\n")
		docID, doc := f.addDocument("CORE.md", initial)
		wantACL := applyProtectedDACL(t, f.path("CORE.md"))
		if err := os.Link(f.path("CORE.md"), filepath.Join(f.projDir, "alias.md")); err != nil {
			t.Fatal(err)
		}
		before := f.snapshot()
		_, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: doc.Revision, MarkerOffset: taskOffsetByIndex(t, doc, 0), Done: true})
		assertPermission(t, err, project.EditReasonBoundaryCheckFailed)
		assertUntouched(t, f, "CORE.md", initial, wantACL, before)
	})

	t.Run("ID and position pair from another document", func(t *testing.T) {
		f := newToggleFixture(t, nil)
		rawA := []byte("- [ ] a\n")
		rawB := []byte("# B\n\n- [ ] b\n")
		idA, docA := f.addDocument("a.md", rawA)
		_, docB := f.addDocument("b.md", rawB)
		aclA := applyProtectedDACL(t, f.path("a.md"))
		aclB := applyProtectedDACL(t, f.path("b.md"))
		before := f.snapshot()
		offsetB := taskOffsetByIndex(t, docB, 0)
		for _, req := range []ToggleRequest{
			{DocumentID: idA, Revision: docB.Revision, MarkerOffset: offsetB, Done: true},
			{DocumentID: idA, Revision: docA.Revision, MarkerOffset: offsetB, Done: true},
		} {
			_, err := f.svc.ToggleTask(ctx, req)
			assertConflict(t, err, "")
		}
		if f.writer.calls != 0 {
			t.Fatal("cross-document pair reached writer")
		}
		assertUntouched(t, f, "a.md", rawA, aclA, before)
		assertUntouched(t, f, "b.md", rawB, aclB, before)
	})

	t.Run("successful write keeps ACL", func(t *testing.T) {
		f := newToggleFixture(t, nil)
		initial := []byte("- [ ] keep acl\n")
		docID, doc := f.addDocument("CORE.md", initial)
		wantACL := applyProtectedDACL(t, f.path("CORE.md"))
		if _, err := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: doc.Revision, MarkerOffset: taskOffsetByIndex(t, doc, 0), Done: true}); err != nil {
			t.Fatalf("toggle: %v", err)
		}
		if got := readDACL(t, f.path("CORE.md")); got != wantACL {
			t.Fatalf("ACL changed: got %s want %s", got, wantACL)
		}
	})
}

func TestTTASK03_SameCapabilityForDetailAndToggle(t *testing.T) {
	ctx := context.Background()
	denied := project.EditReasonConfigurationNotAllowlisted
	cases := []struct {
		name string
		cap  project.EditCapability
	}{
		{name: "editable", cap: project.EditCapability{Editable: true}},
		{name: "not editable", cap: project.EditCapability{Editable: false, ReasonCode: &denied}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newToggleFixture(t, fixedChecker{result: tc.cap})
			initial := []byte("- [ ] capability\n")
			docID, doc := f.addDocument("CORE.md", initial)
			detail, err := f.projSvc.GetProjectDetail(ctx, fixtureProjectID, "")
			if err != nil {
				t.Fatalf("detail: %v", err)
			}
			if len(detail.Documents) != 1 {
				t.Fatalf("detail documents = %d, want 1", len(detail.Documents))
			}
			shown := detail.Documents[0]
			before := f.snapshot()
			_, toggleErr := f.svc.ToggleTask(ctx, ToggleRequest{DocumentID: docID, Revision: shown.Revision, MarkerOffset: taskOffsetByIndex(t, doc, 0), Done: true})

			if shown.Editable != (toggleErr == nil) {
				t.Fatalf("detail editable=%v but toggle err=%v", shown.Editable, toggleErr)
			}
			if shown.Editable {
				if shown.EditReasonCode != nil {
					t.Fatalf("editable detail carries reason %q", *shown.EditReasonCode)
				}
				return
			}
			if shown.EditReasonCode == nil {
				t.Fatal("non-editable detail has no reason code")
			}
			assertPermission(t, toggleErr, *shown.EditReasonCode)
			if f.writer.calls != 0 || f.snapshot() != before || !bytes.Equal(f.readFile("CORE.md"), initial) {
				t.Fatal("capability rejection changed source or DB")
			}
		})
	}
}

func assertUntouched(t *testing.T, f *toggleFixture, rel string, want []byte, wantACL, wantDB string) {
	t.Helper()
	if got := f.readFile(rel); !bytes.Equal(got, want) {
		t.Fatalf("%s content changed: %q", rel, got)
	}
	if got := readDACL(t, f.path(rel)); got != wantACL {
		t.Fatalf("%s ACL changed: got %s want %s", rel, got, wantACL)
	}
	if f.snapshot() != wantDB {
		t.Fatal("DB changed")
	}
	if f.pendingCount() != 0 {
		t.Fatal("pending_updates left behind")
	}
	if f.writer.writes != 0 {
		t.Fatalf("replace reached %d times", f.writer.writes)
	}
}
