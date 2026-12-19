package presentation

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
)

// minimalWebP is a 1x1 lossless WebP image.
var minimalWebP = []byte{
	'R', 'I', 'F', 'F', 0x1a, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'L',
	0x0d, 0, 0, 0, 0x2f, 0, 0, 0, 0x10, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe, 0x07, 0,
}

func encodeTestImage(t *testing.T, encode func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type imageEnv struct {
	ipc     *ProjectService
	store   *db.DB
	project string
	ids     map[string]int64
}

func (env *imageEnv) get(t *testing.T, rel string) project.ImageData {
	t.Helper()
	id, ok := env.ids[rel]
	if !ok {
		t.Fatalf("image %q not indexed; have %v", rel, env.ids)
	}
	res, err := env.ipc.GetImage(context.Background(), id)
	if err != nil {
		t.Fatalf("GetImage(%q): %v", rel, err)
	}
	return res
}

func assertImageReason(t *testing.T, res project.ImageData, want project.ImageReasonCode) {
	t.Helper()
	if res.DataURL != nil || res.ReasonCode == nil || *res.ReasonCode != want {
		got := "<nil>"
		if res.ReasonCode != nil {
			got = string(*res.ReasonCode)
		}
		t.Fatalf("reason = %s (data_url set: %v), want %s", got, res.DataURL != nil, want)
	}
}

func assertDataURL(t *testing.T, res project.ImageData, mime string, data []byte) {
	t.Helper()
	if res.ReasonCode != nil || res.DataURL == nil {
		t.Fatalf("got reason %v, want data URL", res.ReasonCode)
	}
	prefix := "data:" + mime + ";base64,"
	if !strings.HasPrefix(*res.DataURL, prefix) {
		t.Fatalf("data URL prefix = %.40q, want %q", *res.DataURL, prefix)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(*res.DataURL, prefix))
	if err != nil || !bytes.Equal(decoded, data) {
		t.Fatalf("decoded %d bytes (err %v), want %d bytes", len(decoded), err, len(data))
	}
}

func newImageEnv(t *testing.T, root string, files map[string][]byte, readme string) *imageEnv {
	t.Helper()
	ctx := context.Background()
	ts := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	proj := filepath.Join(root, "proj")
	writeTestFile(t, filepath.Join(proj, ".reifu.jsonc"), []byte(`{"project":{"name":"Pics"}}`), ts)
	writeTestFile(t, filepath.Join(proj, "README.md"), []byte(readme), ts)
	for rel, data := range files {
		writeTestFile(t, filepath.Join(proj, filepath.FromSlash(rel)), data, ts)
	}
	store, _, _, _, scanIPC, runOpts := setupTempEnv(t, []string{root}, nil)
	if _, err := scanIPC.TriggerScan(ctx); err != nil {
		t.Fatalf("TriggerScan: %v", err)
	}
	repo := project.NewSQLiteRepository(store)
	svc := project.NewService(repo, project.ServiceOptions{
		ImageLocator: repo,
		ImageReader:  project.NewRootImageReader(runOpts.Opener),
	})
	env := &imageEnv{ipc: NewProjectService(svc), store: store, ids: map[string]int64{}}
	rows, err := store.SQL().QueryContext(ctx, `SELECT id, rel_path FROM images`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var rel string
		if err := rows.Scan(&id, &rel); err != nil {
			t.Fatal(err)
		}
		env.ids[rel] = id
	}
	list, err := env.ipc.ListProjects(ctx)
	if err != nil || len(list.Projects) != 1 {
		t.Fatalf("ListProjects = %+v, %v", list, err)
	}
	env.project = list.Projects[0].ID
	return env
}

func TestGetImage(t *testing.T) {
	ctx := context.Background()
	pngData := encodeTestImage(t, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
	jpegData := encodeTestImage(t, func(b *bytes.Buffer, img image.Image) error { return jpeg.Encode(b, img, nil) })
	gifData := encodeTestImage(t, func(b *bytes.Buffer, img image.Image) error { return gif.Encode(b, img, nil) })
	atLimit := append(append([]byte(nil), pngData...), make([]byte, scan.MaxImageBytes-len(pngData))...)
	overLimit := append(append([]byte(nil), atLimit...), 0)

	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	writeTestFile(t, filepath.Join(outside, "secret.png"), pngData, time.Now())

	readme := strings.Join([]string{
		"# Pics", "",
		"![banner](docs/banner.png) ![j](docs/photo.JPG) ![g](docs/anim.gif) ![w](docs/pic.webp)",
		"![limit](docs/limit.png) ![big](docs/big.png) ![fake](docs/fake.png) ![svg](docs/vector.png)",
		"![gone](docs/gone.png) ![badge](https://img.shields.io/badge.png)", "",
	}, "\n")
	env := newImageEnv(t, root, map[string][]byte{
		"docs/banner.png":  pngData,
		"docs/photo.JPG":   jpegData,
		"docs/anim.gif":    gifData,
		"docs/pic.webp":    minimalWebP,
		"docs/limit.png":   atLimit,
		"docs/big.png":     overLimit,
		"docs/fake.png":    jpegData,
		"docs/vector.png":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"docs/gone.png":    pngData,
		"src-tauri/x.png":  pngData,
		"assets/icon.png":  gifData,
		"docs/unused.webp": minimalWebP,
	}, readme)

	t.Run("project images arrive as data URLs with the right MIME", func(t *testing.T) {
		assertDataURL(t, env.get(t, "docs/banner.png"), "image/png", pngData)
		assertDataURL(t, env.get(t, "docs/photo.JPG"), "image/jpeg", jpegData)
		assertDataURL(t, env.get(t, "docs/anim.gif"), "image/gif", gifData)
		assertDataURL(t, env.get(t, "docs/pic.webp"), "image/webp", minimalWebP)
		assertDataURL(t, env.get(t, "docs/limit.png"), "image/png", atLimit)
	})

	t.Run("list and detail carry the image IDs", func(t *testing.T) {
		list, err := env.ipc.ListProjects(ctx)
		if err != nil {
			t.Fatal(err)
		}
		p := list.Projects[0]
		if p.BannerImageID == nil || *p.BannerImageID != env.ids["docs/banner.png"] ||
			p.IconImageID == nil || *p.IconImageID != env.ids["assets/icon.png"] {
			t.Fatalf("banner=%v icon=%v ids=%v", p.BannerImageID, p.IconImageID, env.ids)
		}
		detail, err := env.ipc.GetProjectDetail(ctx, env.project, "")
		if err != nil {
			t.Fatal(err)
		}
		if wt := detail.Worktrees[0]; wt.BannerImageID == nil || *wt.BannerImageID != *p.BannerImageID {
			t.Fatalf("worktree banner = %v", wt.BannerImageID)
		}
		var imageIDs []int64
		for _, doc := range detail.Documents {
			for _, b := range doc.Blocks {
				if b.Kind == project.BlockKindImage {
					imageIDs = append(imageIDs, b.ImageID)
				}
				if strings.Contains(b.Text, "badge") || strings.Contains(b.Text, "shields") {
					t.Fatalf("external image leaked into block %+v", b)
				}
			}
		}
		if len(imageIDs) != 9 || imageIDs[0] != env.ids["docs/banner.png"] {
			t.Fatalf("image block IDs = %v", imageIDs)
		}
		if _, ok := env.ids["docs/unused.webp"]; ok {
			t.Fatal("unreferenced image was indexed")
		}
	})

	t.Run("over the limit, mismatched and svg content are refused", func(t *testing.T) {
		assertImageReason(t, env.get(t, "docs/big.png"), project.ImageReasonTooLarge)
		assertImageReason(t, env.get(t, "docs/fake.png"), project.ImageReasonUnsupported)
		assertImageReason(t, env.get(t, "docs/vector.png"), project.ImageReasonUnsupported)
	})

	t.Run("missing file and unknown IDs are not_found", func(t *testing.T) {
		if err := os.Remove(filepath.Join(root, "proj", "docs", "gone.png")); err != nil {
			t.Fatal(err)
		}
		assertImageReason(t, env.get(t, "docs/gone.png"), project.ImageReasonNotFound)
		for _, id := range []int64{0, -1, 999999} {
			res, err := env.ipc.GetImage(ctx, id)
			if err != nil {
				t.Fatalf("GetImage(%d): %v", id, err)
			}
			assertImageReason(t, res, project.ImageReasonNotFound)
		}
	})

	t.Run("rewritten DB paths never read outside the boundary", func(t *testing.T) {
		id := env.ids["docs/banner.png"]
		if runtime.GOOS == "windows" {
			link := filepath.Join(root, "proj", "linked")
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J: %v (%s)", err, out)
			}
			if _, err := os.ReadFile(filepath.Join(link, "secret.png")); err != nil {
				t.Fatalf("junction does not reach the outside file: %v", err)
			}
		}
		for _, rel := range []string{
			"../../outside/secret.png", "docs/../../../outside/secret.png", "linked/secret.png",
			filepath.ToSlash(filepath.Join(outside, "secret.png")), `..\..\outside\secret.png`, "docs/vector.svg",
		} {
			mustExec(t, env.store, `UPDATE images SET rel_path = ? WHERE id = ?`, rel, id)
			res, err := env.ipc.GetImage(ctx, id)
			if err != nil {
				t.Fatalf("GetImage with rel_path %q: %v", rel, err)
			}
			if res.DataURL != nil {
				t.Fatalf("rel_path %q returned image data", rel)
			}
		}
		mustExec(t, env.store, `UPDATE images SET rel_path = 'docs/banner.png' WHERE id = ?`, id)
		mustExec(t, env.store, `UPDATE worktrees SET root_path = ?`, outside)
		res, err := env.ipc.GetImage(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		assertImageReason(t, res, project.ImageReasonNotFound)
		mustExec(t, env.store, `UPDATE worktrees SET root_path = ?`, filepath.Join(root, "proj"))
		assertDataURL(t, env.get(t, "docs/banner.png"), "image/png", pngData)
	})

	t.Run("unreachable root is offline", func(t *testing.T) {
		if err := os.Rename(root, root+"-moved"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Rename(root+"-moved", root) })
		assertImageReason(t, env.get(t, "docs/banner.png"), project.ImageReasonOffline)
	})
}
