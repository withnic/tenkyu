//go:build windows

package uncworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/windows"
)

var testCandidateAttributes = ShareAttributes{
	Provider:        "wnnc:0x00ff0000",
	ProviderVersion: "1.0.0",
	FileSystem:      "mock9p",
}

type write03Recorder struct {
	queries      atomic.Int32
	targetOpens  atomic.Int32
	replaceCalls atomic.Int32
}

func (r *write03Recorder) options(query AttributeQuery, allowlist []ShareAttributes, replaceErr error) FSHandlerOptions {
	opts := FSHandlerOptions{
		queryAttributes: func(target VerifiedTarget) (ShareAttributes, error) {
			r.queries.Add(1)
			return query(target)
		},
		allowlist: allowlist,
	}
	opts.replaceOptions.BeforeTargetOpen = func() error {
		r.targetOpens.Add(1)
		return nil
	}
	if replaceErr != nil {
		opts.replaceOptions.ReplaceFile = func(string, string) error {
			r.replaceCalls.Add(1)
			return replaceErr
		}
	}
	return opts
}

func (r *write03Recorder) assertNoWriteAttempt(t *testing.T) {
	t.Helper()
	if n := r.targetOpens.Load(); n != 0 {
		t.Fatalf("safereplace target opens = %d, want 0", n)
	}
	if n := r.replaceCalls.Load(); n != 0 {
		t.Fatalf("replace calls = %d, want 0", n)
	}
}

func fixedAttributes(attrs ShareAttributes, err error) AttributeQuery {
	return func(VerifiedTarget) (ShareAttributes, error) { return attrs, err }
}

func TestTWRITE03_CapabilityDenialReasons(t *testing.T) {
	const content = "# Doc\n- [ ] one\n"
	otherVersion := testCandidateAttributes
	otherVersion.ProviderVersion = "2.0.0"

	cases := []struct {
		name      string
		query     AttributeQuery
		allowlist []ShareAttributes
		want      ReasonCode
	}{
		{"attributes unavailable even if allowlisted", fixedAttributes(testCandidateAttributes, errAttributesUnavailable), []ShareAttributes{testCandidateAttributes}, ReasonAttributesUnavailable},
		{"provider missing", fixedAttributes(ShareAttributes{ProviderVersion: "1.0.0", FileSystem: "mock9p"}, nil), []ShareAttributes{testCandidateAttributes}, ReasonAttributesMissing},
		{"provider version missing", fixedAttributes(ShareAttributes{Provider: "wnnc:0x00ff0000", FileSystem: "mock9p"}, nil), []ShareAttributes{testCandidateAttributes}, ReasonAttributesMissing},
		{"file system missing", fixedAttributes(ShareAttributes{Provider: "wnnc:0x00ff0000", ProviderVersion: "1.0.0"}, nil), []ShareAttributes{testCandidateAttributes}, ReasonAttributesMissing},
		{"product empty allowlist", fixedAttributes(testCandidateAttributes, nil), nil, ReasonConfigurationNotAllowlisted},
		{"version differs from allowlist", fixedAttributes(otherVersion, nil), []ShareAttributes{testCandidateAttributes}, ReasonConfigurationNotAllowlisted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			docPath := filepath.Join(rootDir, "CORE.md")
			mustWriteFile(t, docPath, content)
			before := mustReadBytes(t, docPath)

			rec := &write03Recorder{}
			client := startTestWorkerClient(t, rootDir, NewFSHandlerWithOptions(rec.options(tc.query, tc.allowlist, nil)))
			defer func() { _ = client.Close() }()

			stat, err := client.Stat(context.Background(), "CORE.md")
			if err != nil {
				t.Fatalf("Stat: %v", err)
			}
			if stat.Capability == nil || stat.Capability.Editable || stat.Capability.ReasonCode != tc.want {
				t.Fatalf("Stat capability = %+v, want editable=false reason=%s", stat.Capability, tc.want)
			}

			_, err = client.Replace(context.Background(), ReplaceRequest{
				RelPath:      "CORE.md",
				Revision:     sha256Hex(before),
				MarkerOffset: int64(strings.Index(content, "[ ]") + 1),
				Done:         true,
			})
			assertCapabilityReason(t, err, tc.want)
			if rec.queries.Load() != 2 {
				t.Fatalf("attribute queries = %d, want 2 (detail and replace)", rec.queries.Load())
			}
			rec.assertNoWriteAttempt(t)
			assertBytesEqual(t, docPath, before)
			assertNoReplaceTemps(t, rootDir)
		})
	}
}

func TestTWRITE03_BoundaryFailureSkipsAttributesAndWrites(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(rootDir, ".git"), outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const content = "# Doc\n- [ ] one\n"
	outsidePath := filepath.Join(outsideDir, "doc.md")
	gitPath := filepath.Join(rootDir, ".git", "doc.md")
	mustWriteFile(t, outsidePath, content)
	mustWriteFile(t, gitPath, content)
	makeTestJunction(t, filepath.Join(rootDir, "escape"), outsideDir)
	before := []byte(content)

	rec := &write03Recorder{}
	opts := rec.options(fixedAttributes(testCandidateAttributes, nil), []ShareAttributes{testCandidateAttributes}, nil)
	client := startTestWorkerClient(t, rootDir, NewFSHandlerWithOptions(opts))
	defer func() { _ = client.Close() }()

	for _, rel := range []string{"../outside/doc.md", "escape/doc.md", ".git/doc.md", `C:\outside\doc.md`} {
		if _, err := client.Stat(context.Background(), rel); !isBoundaryReason(err) {
			t.Fatalf("Stat(%q) err = %v, want boundary_check_failed", rel, err)
		}
		_, err := client.Replace(context.Background(), ReplaceRequest{
			RelPath:      rel,
			Revision:     sha256Hex(before),
			MarkerOffset: int64(strings.Index(content, "[ ]") + 1),
			Done:         true,
		})
		assertCapabilityReason(t, err, ReasonBoundaryCheckFailed)
	}
	if n := rec.queries.Load(); n != 0 {
		t.Fatalf("attribute queries after boundary failure = %d, want 0", n)
	}
	rec.assertNoWriteAttempt(t)
	assertBytesEqual(t, outsidePath, before)
	assertBytesEqual(t, gitPath, before)
	assertNoReplaceTemps(t, outsideDir)
}

func TestTWRITE03_AllowlistedSingleByteUpdate(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{"LF", "# Doc\n\n- [ ] one\n- [x] two\n\n```\n- [ ] code\n```\n"},
		{"CRLF", "# Doc\r\n\r\n- [ ] one\r\n- [x] two\r\n\r\n```\r\n- [ ] code\r\n```\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			docPath := filepath.Join(rootDir, "plan.md")
			mustWriteFile(t, docPath, tc.content)
			dacl := applyTestProtectedDACL(t, docPath)
			before := mustReadBytes(t, docPath)
			offset := int64(strings.Index(tc.content, "[ ]") + 1)

			rec := &write03Recorder{}
			opts := rec.options(fixedAttributes(testCandidateAttributes, nil), []ShareAttributes{testCandidateAttributes}, nil)
			client := startTestWorkerClient(t, rootDir, NewFSHandlerWithOptions(opts))
			defer func() { _ = client.Close() }()

			stat, err := client.Stat(context.Background(), "plan.md")
			if err != nil || stat.Capability == nil || !stat.Capability.Editable || stat.Capability.ReasonCode != "" {
				t.Fatalf("Stat capability = %+v err=%v, want editable", stat.Capability, err)
			}
			res, err := client.Replace(context.Background(), ReplaceRequest{
				RelPath:      "plan.md",
				Revision:     sha256Hex(before),
				MarkerOffset: offset,
				Done:         true,
			})
			if err != nil {
				t.Fatalf("Replace: %v", err)
			}
			after := mustReadBytes(t, docPath)
			assertOnlyByteChanged(t, before, after, offset, 'x')
			if !res.Changed || res.Revision != sha256Hex(after) || res.Size != int64(len(after)) {
				t.Fatalf("ReplaceResult = %+v, want changed with revision of new bytes", res)
			}
			if got := readTestDACL(t, docPath); got != dacl {
				t.Fatalf("DACL changed: before=%s after=%s", dacl, got)
			}
			assertNoReplaceTemps(t, rootDir)

			_, err = client.Replace(context.Background(), ReplaceRequest{
				RelPath:      "plan.md",
				Revision:     sha256Hex(before),
				MarkerOffset: offset,
				Done:         true,
			})
			var protoErr *ProtocolError
			if !errors.As(err, &protoErr) || protoErr.Code != ErrCodeConflict {
				t.Fatalf("stale revision err = %v, want conflict", err)
			}
			assertBytesEqual(t, docPath, after)
		})
	}
}

func TestTWRITE03_AllowlistedReplaceFailureKeepsOriginal(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{"LF", "# Doc\n- [x] done\n"},
		{"CRLF", "# Doc\r\n- [x] done\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			docPath := filepath.Join(rootDir, "plan.md")
			mustWriteFile(t, docPath, tc.content)
			dacl := applyTestProtectedDACL(t, docPath)
			before := mustReadBytes(t, docPath)

			rec := &write03Recorder{}
			opts := rec.options(fixedAttributes(testCandidateAttributes, nil), []ShareAttributes{testCandidateAttributes}, errors.New("injected replace failure"))
			client := startTestWorkerClient(t, rootDir, NewFSHandlerWithOptions(opts))
			defer func() { _ = client.Close() }()

			_, err := client.Replace(context.Background(), ReplaceRequest{
				RelPath:      "plan.md",
				Revision:     sha256Hex(before),
				MarkerOffset: int64(strings.Index(tc.content, "[x]") + 1),
				Done:         false,
			})
			var protoErr *ProtocolError
			if !errors.As(err, &protoErr) || protoErr.Code != ErrCodeIOError {
				t.Fatalf("Replace err = %v, want io_error", err)
			}
			if rec.replaceCalls.Load() != 1 {
				t.Fatalf("replace calls = %d, want 1", rec.replaceCalls.Load())
			}
			assertBytesEqual(t, docPath, before)
			if got := readTestDACL(t, docPath); got != dacl {
				t.Fatalf("DACL changed after failure: before=%s after=%s", dacl, got)
			}
			assertNoReplaceTemps(t, rootDir)
		})
	}
}

func TestTWRITE03_ProductAllowlistIsEmpty(t *testing.T) {
	if len(productAllowlist) != 0 {
		t.Fatalf("product allowlist = %+v, want empty until M-WSL records a guarantee", productAllowlist)
	}
}

func assertCapabilityReason(t *testing.T, err error, want ReasonCode) {
	t.Helper()
	got, ok := CapabilityReason(err)
	if !ok || got != want {
		t.Fatalf("capability reason = %q (ok=%v, err=%v), want %q", got, ok, err, want)
	}
}

func isBoundaryReason(err error) bool {
	got, ok := CapabilityReason(err)
	return ok && got == ReasonBoundaryCheckFailed
}

func mustReadBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertBytesEqual(t *testing.T, path string, want []byte) {
	t.Helper()
	if got := mustReadBytes(t, path); string(got) != string(want) {
		t.Fatalf("%s changed: got %q want %q", path, got, want)
	}
}

func assertOnlyByteChanged(t *testing.T, before, after []byte, offset int64, wantByte byte) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("length changed: before=%d after=%d", len(before), len(after))
	}
	for i := range before {
		if int64(i) == offset {
			if after[i] != wantByte {
				t.Fatalf("byte at %d = %q, want %q", i, after[i], wantByte)
			}
			continue
		}
		if before[i] != after[i] {
			t.Fatalf("unexpected change at offset %d", i)
		}
	}
}

func assertNoReplaceTemps(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tenkyu-replace-") {
			t.Fatalf("leftover temp file: %s", entry.Name())
		}
	}
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func applyTestProtectedDACL(t *testing.T, path string) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;AU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	return readTestDACL(t, path)
}

func readTestDACL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}
