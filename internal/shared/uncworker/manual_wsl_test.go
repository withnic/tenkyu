//go:build windows && wslmanual

package uncworker

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"tenkyu/internal/shared/pathguard"
)

// M-WSL entry point (001 実機確認). Run "-prepare" first, capture stat/getfacl on Ubuntu, then run without it.
var (
	manualRoot    = flag.String("root", "", "isolated WSL UNC root that receives the M-WSL fixture")
	manualPrepare = flag.Bool("prepare", false, "create the M-WSL fixture and exit")
)

const manualFixtureDir = "tenkyu-mwsl-fixture"

var manualFixtureFiles = map[string]string{
	"normal-lf.md":   "# M-WSL\n- [ ] normal lf\n",
	"normal-crlf.md": "# M-WSL\r\n- [ ] normal crlf\r\n",
	"hardlink.md":    "# M-WSL\n- [ ] hard link\n",
	"writer.md":      "# M-WSL\n- [ ] competing writer\n",
	"readonly.md":    "# M-WSL\n- [ ] permission denied\n",
}

const (
	manualHardlinkAlias = "hardlink-alias.md"
	manualReadOnlyMode  = 0o444
)

func TestManualReplace(t *testing.T) {
	root, err := pathguard.ParsePath(*manualRoot)
	if err != nil || root.Environment != pathguard.EnvironmentWSL2 {
		t.Fatalf("-root must be an isolated WSL UNC directory, got %q (%v)", *manualRoot, err)
	}
	fixture := filepath.Join(root.Path, manualFixtureDir)
	if *manualPrepare {
		prepareManualFixture(t, fixture)
		return
	}
	for name, content := range manualFixtureFiles {
		if got := mustReadBytes(t, filepath.Join(fixture, name)); string(got) != content {
			t.Fatalf("%s differs from the prepared fixture; delete %s and rerun with -prepare", name, fixture)
		}
	}

	product := startTestWorkerClient(t, fixture, NewFSHandler())
	stat, err := product.Stat(context.Background(), "normal-lf.md")
	_ = product.Close()
	if err != nil || stat.Capability == nil {
		t.Fatalf("product Stat = %+v err=%v", stat, err)
	}
	t.Logf("product capability (empty allowlist): %+v", *stat.Capability)
	if stat.Capability.Editable {
		t.Fatalf("product allowlist must keep WSL read-only")
	}

	attrs := queryManualAttributes(t, fixture)
	t.Logf("candidate attributes injected for %s only: %+v", fixture, attrs)
	client := startTestWorkerClient(t, fixture, NewFSHandlerWithOptions(FSHandlerOptions{allowlist: []ShareAttributes{attrs}}))
	defer func() { _ = client.Close() }()

	for _, name := range []string{"normal-lf.md", "normal-crlf.md"} {
		path := filepath.Join(fixture, name)
		before, dacl := mustReadBytes(t, path), readTestDACL(t, path)
		offset := int64(strings.Index(manualFixtureFiles[name], "[ ]") + 1)
		res, err := manualReplace(client, name, before, offset)
		if err != nil {
			t.Errorf("%s: Replace err = %v, want success", name, err)
			continue
		}
		after := mustReadBytes(t, path)
		assertOnlyByteChanged(t, before, after, offset, 'x')
		if got := readTestDACL(t, path); got != dacl {
			t.Errorf("%s: Windows DACL view changed: %s -> %s", name, dacl, got)
		}
		t.Logf("%s: replaced, revision=%s size=%d; compare stat/getfacl on Ubuntu", name, res.Revision, res.Size)
	}

	manualExpectRejected(t, client, fixture, "hardlink.md", func() {})
	assertBytesEqual(t, filepath.Join(fixture, manualHardlinkAlias), []byte(manualFixtureFiles["hardlink.md"]))

	manualExpectRejected(t, client, fixture, "writer.md", func() {
		h := openManualCompetingWriter(t, filepath.Join(fixture, "writer.md"))
		t.Cleanup(func() { _ = windows.CloseHandle(h) })
	})
	manualExpectRejected(t, client, fixture, "readonly.md", func() {})
}

func prepareManualFixture(t *testing.T, fixture string) {
	if _, err := os.Lstat(fixture); err == nil {
		t.Fatalf("fixture %s already exists; remove it before -prepare", fixture)
	}
	if err := os.Mkdir(fixture, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range manualFixtureFiles {
		mustWriteFile(t, filepath.Join(fixture, name), content)
	}
	if err := os.Link(filepath.Join(fixture, "hardlink.md"), filepath.Join(fixture, manualHardlinkAlias)); err != nil {
		t.Fatalf("create hard link: %v", err)
	}
	if err := os.Chmod(filepath.Join(fixture, "readonly.md"), manualReadOnlyMode); err != nil {
		t.Fatalf("chmod readonly.md: %v", err)
	}
	t.Logf("prepared %s; capture stat, getfacl and copies on Ubuntu, then rerun without -prepare", fixture)
}

func queryManualAttributes(t *testing.T, fixture string) ShareAttributes {
	t.Helper()
	var attrs ShareAttributes
	var queryErr error
	probe := NewFSHandlerWithOptions(FSHandlerOptions{queryAttributes: func(target VerifiedTarget) (ShareAttributes, error) {
		h, err := openRawHandle(target.AbsolutePath, windows.FILE_READ_ATTRIBUTES)
		if err != nil {
			queryErr = err
			return ShareAttributes{}, err
		}
		defer closeVerifiedHandle(h)
		attrs, queryErr = queryShareAttributes(h)
		return attrs, queryErr
	}})
	client := startTestWorkerClient(t, fixture, probe)
	defer func() { _ = client.Close() }()
	if _, err := client.Stat(context.Background(), "normal-lf.md"); err != nil {
		t.Fatalf("attribute Stat: %v", err)
	}
	if queryErr != nil || !attrs.complete() {
		t.Fatalf("candidate attributes not identifiable: %+v err=%v", attrs, queryErr)
	}
	return attrs
}

func manualReplace(client *Client, name string, current []byte, offset int64) (ReplaceResult, error) {
	return client.Replace(context.Background(), ReplaceRequest{
		RelPath:      name,
		Revision:     sha256Hex(current),
		MarkerOffset: offset,
		Done:         true,
	})
}

func manualExpectRejected(t *testing.T, client *Client, fixture, name string, setup func()) {
	t.Helper()
	path := filepath.Join(fixture, name)
	before := mustReadBytes(t, path)
	setup()
	_, err := manualReplace(client, name, before, int64(strings.Index(manualFixtureFiles[name], "[ ]")+1))
	var protoErr *ProtocolError
	if err == nil || !errors.As(err, &protoErr) {
		t.Errorf("%s: Replace err = %v, want a protocol rejection", name, err)
	} else {
		t.Logf("%s: rejected with %s", name, protoErr.Code)
	}
	assertBytesEqual(t, path, before)
	assertNoReplaceTemps(t, fixture)
}

func openManualCompetingWriter(t *testing.T, path string) windows.Handle {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
