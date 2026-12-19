package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"testing/fstest"
)

type gitCall struct {
	dir  string
	args string
}

type fakeGit struct {
	calls []gitCall
}

func (g *fakeGit) Run(dir string, _ []string, args ...string) error {
	g.calls = append(g.calls, gitCall{dir: dir, args: strings.Join(args, " ")})
	return nil
}

func (g *fakeGit) commitDirs() []string {
	var dirs []string
	for _, c := range g.calls {
		if strings.HasPrefix(c.args, "commit ") {
			dirs = append(dirs, filepath.Base(c.dir))
		}
	}
	return dirs
}

func snapshot(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAccept01Dataset(t *testing.T) {
	projects := BuildDataset(1)
	if len(projects) != ProjectCount {
		t.Fatalf("projects = %d, want %d", len(projects), ProjectCount)
	}
	docs, withProgress, withProgressTable := 0, 0, 0
	for _, p := range projects {
		if len(p.Files) != DocsPerProject+1 {
			t.Fatalf("%s files = %d, want %d docs + metadata", p.Dir, len(p.Files), DocsPerProject)
		}
		for _, f := range p.Files {
			if f.Path == reifuMetadataFile {
				if !bytes.Contains(f.Data, []byte(fmt.Sprintf("%q", p.Name))) {
					t.Errorf("%s metadata lacks project name", p.Dir)
				}
				continue
			}
			docs++
			if len(f.Data) != DocumentBytes {
				t.Errorf("%s/%s size = %d, want %d", p.Dir, f.Path, len(f.Data), DocumentBytes)
			}
			if bytes.Contains(f.Data, []byte("進捗")) {
				withProgress++
			}
			if bytes.Contains(f.Data, []byte("進捗表")) {
				withProgressTable++
			}
			if bytes.Contains(f.Data, []byte("\r")) {
				t.Errorf("%s/%s contains CR", p.Dir, f.Path)
			}
			done := bytes.Count(f.Data, []byte("- [x] "))
			open := bytes.Count(f.Data, []byte("- [ ] "))
			if done != DoneTasksPerDoc || open != TasksPerDocument-DoneTasksPerDoc {
				t.Errorf("%s/%s tasks done=%d open=%d", p.Dir, f.Path, done, open)
			}
		}
	}
	if docs != ProjectCount*DocsPerProject {
		t.Fatalf("documents = %d, want %d", docs, ProjectCount*DocsPerProject)
	}
	if withProgress != docs || withProgressTable != ProjectCount {
		t.Fatalf("keyword docs 進捗=%d 進捗表=%d, want %d / %d", withProgress, withProgressTable, docs, ProjectCount)
	}
}

func TestAccept01DatasetDeterministic(t *testing.T) {
	a, b, c := BuildDataset(1), BuildDataset(1), BuildDataset(2)
	same, differs := true, false
	for i := range a {
		for j := range a[i].Files {
			if !bytes.Equal(a[i].Files[j].Data, b[i].Files[j].Data) {
				same = false
			}
			if !bytes.Equal(a[i].Files[j].Data, c[i].Files[j].Data) {
				differs = true
			}
		}
	}
	if !same {
		t.Fatal("same seed produced different data")
	}
	if !differs {
		t.Fatal("different seed produced identical data")
	}
}

func TestAccept01Generate(t *testing.T) {
	root := filepath.Join(t.TempDir(), "accept")
	git := &fakeGit{}
	res, err := Generate(root, 1, git)
	if err != nil {
		t.Fatal(err)
	}
	if res.Projects != ProjectCount || res.Documents != ProjectCount*DocsPerProject || res.Commits != ProjectCount {
		t.Fatalf("result = %+v", res)
	}
	files := snapshot(t, root)
	if len(files) != ProjectCount*(DocsPerProject+1) {
		t.Fatalf("written files = %d", len(files))
	}
	info, err := os.Stat(filepath.Join(root, MutateProjectDir, filepath.FromSlash(MutateDocument)))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(FixtureTime) {
		t.Fatalf("mtime = %v, want %v", info.ModTime(), FixtureTime)
	}
	if got := len(git.commitDirs()); got != ProjectCount {
		t.Fatalf("commits = %d, want %d", got, ProjectCount)
	}
	inits := 0
	for _, c := range git.calls {
		if strings.HasPrefix(c.args, "init ") {
			inits++
		}
	}
	if inits != ProjectCount {
		t.Fatalf("git init = %d, want %d", inits, ProjectCount)
	}

	if _, err := Generate(root, 1, &fakeGit{}); err == nil {
		t.Fatal("Generate accepted a non-empty root")
	}
	if got := snapshot(t, root); len(got) != len(files) {
		t.Fatalf("refused generate changed files: %d -> %d", len(files), len(got))
	}
}

func TestAccept01MutateChangesOneDocument(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%t", commit), func(t *testing.T) {
			root := t.TempDir()
			if _, err := Generate(root, 1, &fakeGit{}); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, root)
			git := &fakeGit{}
			res, err := Mutate(root, 1, commit, git)
			if err != nil {
				t.Fatal(err)
			}
			after := snapshot(t, root)
			var changed []string
			for p, data := range after {
				if !bytes.Equal(before[p], data) {
					changed = append(changed, p)
				}
			}
			want := MutateProjectDir + "/" + MutateDocument
			if len(changed) != 1 || changed[0] != want || len(after) != len(before) {
				t.Fatalf("changed = %v, want [%s]", changed, want)
			}
			if res.SizeAfter == res.SizeBefore || res.SizeAfter != len(after[want]) {
				t.Fatalf("size %d -> %d", res.SizeBefore, res.SizeAfter)
			}
			dirs := git.commitDirs()
			if commit && (len(dirs) != 1 || dirs[0] != MutateProjectDir || !res.CommitAdded) {
				t.Fatalf("commit dirs = %v", dirs)
			}
			if !commit && len(git.calls) != 0 {
				t.Fatalf("git calls without commit: %v", git.calls)
			}
		})
	}
	if _, err := Mutate(t.TempDir(), 0, false, &fakeGit{}); err == nil {
		t.Fatal("round 0 accepted")
	}
}

func TestAccept01Median(t *testing.T) {
	csvText := "\xef\xbb\xbf環境,ID,操作,回,経過 ms\n" +
		"windows,M-IPC,list,1,9\nwindows,M-IPC,list,2,3.5\nwindows,M-IPC,list,3,7\nwindows,M-IPC,list,4,1\nwindows,M-IPC,list,5,12\n" +
		"windows,M-SCAN,A,1,800\nwindows,M-SCAN,A,2,700\nwindows,M-SCAN,A,3,900\nwindows,M-SCAN,A,4,650\nwindows,M-SCAN,A,5,1000\n"
	ms, err := ParseMeasurements(strings.NewReader(csvText))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2*RunsPerCondition {
		t.Fatalf("rows = %d", len(ms))
	}
	sums, err := Summarize(ms)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 {
		t.Fatalf("conditions = %d", len(sums))
	}
	if sums[0].ID != "M-IPC" || sums[0].MedianMS != 7 || len(sums[0].Values) != RunsPerCondition {
		t.Fatalf("M-IPC summary = %+v", sums[0])
	}
	if sums[1].ID != "M-SCAN" || sums[1].MedianMS != 800 {
		t.Fatalf("M-SCAN summary = %+v", sums[1])
	}
	var out bytes.Buffer
	if err := WriteSummary(&out, sums); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "windows,M-IPC,list,5,7,1 3.5 7 9 12") {
		t.Fatalf("summary output:\n%s", out.String())
	}
}

func TestAccept01MedianRejectsIncompleteRuns(t *testing.T) {
	cases := map[string]string{
		"four runs": "w,M-IPC,list,1,1\nw,M-IPC,list,2,2\nw,M-IPC,list,3,3\nw,M-IPC,list,4,4\n",
		"duplicate": "w,M-IPC,list,1,1\nw,M-IPC,list,1,2\nw,M-IPC,list,3,3\nw,M-IPC,list,4,4\nw,M-IPC,list,5,5\n",
	}
	for name, text := range cases {
		ms, err := ParseMeasurements(strings.NewReader(text))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if _, err := Summarize(ms); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	for _, bad := range []string{"w,M-IPC,list,6,1\n", "w,M-IPC,list,1,-1\n", "w,,list,1,1\n", ""} {
		if _, err := ParseMeasurements(strings.NewReader(bad)); err == nil {
			t.Fatalf("parse accepted %q", bad)
		}
	}
}

func TestDistCheckBuildInfo(t *testing.T) {
	good := &debug.BuildInfo{Path: distMainPath, Settings: []debug.BuildSetting{
		{Key: "CGO_ENABLED", Value: "0"}, {Key: "-trimpath", Value: "true"}, {Key: "GOOS", Value: "windows"},
	}}
	if err := CheckBuildInfo(good); err != nil {
		t.Fatal(err)
	}
	cgo := &debug.BuildInfo{Path: distMainPath, Settings: []debug.BuildSetting{
		{Key: "CGO_ENABLED", Value: "1"}, {Key: "-trimpath", Value: "true"}, {Key: "GOOS", Value: "windows"},
	}}
	if err := CheckBuildInfo(cgo); err == nil {
		t.Fatal("CGO_ENABLED=1 accepted")
	}
	if err := CheckBuildInfo(&debug.BuildInfo{Path: "other", Settings: good.Settings}); err == nil {
		t.Fatal("other main package accepted")
	}
}

func TestDistCheckEmbeddedAssets(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":       {Data: []byte("<html>tenkyu</html>")},
		"assets/index.js":  {Data: []byte("console.log(1)")},
		"assets/index.css": {Data: []byte("body{}")},
	}
	image := []byte("MZ..<html>tenkyu</html>..console.log(1)..body{}..")
	n, err := CheckEmbeddedAssets(image, dist)
	if err != nil || n != len(dist) {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := CheckEmbeddedAssets([]byte("MZ..<html>tenkyu</html>"), dist); err == nil {
		t.Fatal("missing asset accepted")
	}
	if _, err := CheckEmbeddedAssets(image, fstest.MapFS{}); err == nil {
		t.Fatal("empty dist accepted")
	}
}

func TestDistCheckBindingIDs(t *testing.T) {
	bindings := fstest.MapFS{
		"svc.ts":    {Data: []byte("return $Call.ByID(1577377871);\nreturn $Call.ByID(42, id);")},
		"models.ts": {Data: []byte("export class X {}")},
	}
	ids, err := collectBindingIDs(bindings)
	if err != nil || len(ids) != 2 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	if err := CheckBindingIDs("V(0x5e04e04f);V(42)", ids); err != nil {
		t.Fatal(err)
	}
	if err := CheckBindingIDs("V(0x5e04e04f)", ids); err == nil {
		t.Fatal("missing binding ID accepted")
	}
	if err := CheckBindingIDs("V(1)", nil); err == nil {
		t.Fatal("empty binding IDs accepted")
	}
}
