package main

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path"
	"strings"
	"time"
)

const (
	ProjectCount      = 50
	DocsPerProject    = 10
	DocumentBytes     = 4096
	TasksPerDocument  = 4
	DoneTasksPerDoc   = 2
	MutateProjectDir  = "project-01"
	MutateDocument    = "docs/progress.md"
	reifuMetadataFile = ".reifu.jsonc"
	// Slack keeps the last filler sentence from overshooting DocumentBytes before padding.
	fillerSlackBytes = 64
	padLinePrefix    = "補足:"
)

// FixtureTime is the fixed mtime and commit date of the generated dataset.
var FixtureTime = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// DocumentPaths are the 10 allowed documents generated for every project (CORE.md, root docs, docs/**).
var DocumentPaths = []string{
	"CORE.md",
	"BASE.md",
	"SPEC.md",
	"README.md",
	"docs/design/01_overview.md",
	"docs/design/02_data.md",
	"docs/specs/001_feature.md",
	"docs/progress.md",
	"docs/notes/2026/memo.md",
	"docs/notes/2026/deep/archive.md",
}

var stackChoices = [][]string{
	{"Go"},
	{"TypeScript", "Vite"},
	{"Rust"},
	{"Python"},
	{"Go", "SQLite"},
}

var fillerSentences = []string{
	"この節では画面の構成と操作の流れを説明する。",
	"利用者は一覧から対象を選び、詳細を確認する。",
	"設定ファイルの読み込みに失敗した場合は理由を表示する。",
	"検索結果は抜粋とともに表示し、選択すると該当箇所へ移動する。",
	"差分走査では変更のあった文書だけを読み直す。",
	"索引は失っても原本から作り直せる。",
	"外部サービスとの連携は対象外とする。",
	"テストは一時領域の架空データで完結させる。",
}

// FixtureFile is one generated file relative to the dataset root (slash separated).
type FixtureFile struct {
	Path string
	Data []byte
}

// FixtureProject is one generated reifu project with its files.
type FixtureProject struct {
	Dir   string
	Name  string
	Files []FixtureFile
}

// BuildDataset returns the deterministic 50 project × 10 document dataset for seed.
func BuildDataset(seed uint64) []FixtureProject {
	rng := rand.New(rand.NewPCG(seed, seed))
	projects := make([]FixtureProject, 0, ProjectCount)
	for p := 1; p <= ProjectCount; p++ {
		dir := fmt.Sprintf("project-%02d", p)
		name := fmt.Sprintf("accept-%02d", p)
		stack := stackChoices[rng.IntN(len(stackChoices))]
		files := []FixtureFile{{Path: reifuMetadataFile, Data: reifuMetadata(name, stack)}}
		for d, docPath := range DocumentPaths {
			files = append(files, FixtureFile{
				Path: docPath,
				Data: buildDocument(rng, name, p, d+1, docPath),
			})
		}
		projects = append(projects, FixtureProject{Dir: dir, Name: name, Files: files})
	}
	return projects
}

func reifuMetadata(name string, stack []string) []byte {
	quoted := make([]string, len(stack))
	for i, s := range stack {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return fmt.Appendf(nil, "{\n  // tenkyu acceptance fixture\n  \"version\": 1,\n  \"project\": {\"name\": %q},\n  \"workflow\": {\"stack\": [%s]}\n}\n",
		name, strings.Join(quoted, ", "))
}

func buildDocument(rng *rand.Rand, name string, project, doc int, docPath string) []byte {
	var b bytes.Buffer
	title := strings.TrimSuffix(path.Base(docPath), ".md")
	fmt.Fprintf(&b, "# %s %s\n\n", name, title)
	fmt.Fprintf(&b, "%s の %s は検収用の架空文書で、進捗の確認に使う。\n\n", name, title)
	if docPath == MutateDocument {
		b.WriteString("## 開発進捗表\n\n")
		fmt.Fprintf(&b, "| 項目 | 状態 |\n| --- | --- |\n| 文書 %02d | 進行中 |\n\n", doc)
	}
	b.WriteString("## タスク\n\n")
	for k := 1; k <= TasksPerDocument; k++ {
		mark := " "
		if k <= DoneTasksPerDoc {
			mark = "x"
		}
		fmt.Fprintf(&b, "- [%s] タスク %02d-%02d-%d\n", mark, project, doc, k)
	}
	b.WriteString("\n## 本文\n\n")
	for {
		sentence := fillerSentences[rng.IntN(len(fillerSentences))]
		if b.Len()+len(sentence)+1+fillerSlackBytes > DocumentBytes {
			break
		}
		b.WriteString(sentence)
		b.WriteByte('\n')
	}
	pad := DocumentBytes - b.Len() - len(padLinePrefix) - 1
	b.WriteString(padLinePrefix)
	b.WriteString(strings.Repeat(".", pad))
	b.WriteByte('\n')
	return b.Bytes()
}

// MutatedDocument returns the content of the measured document after round n of M-SCAN.
func MutatedDocument(current []byte, round int) []byte {
	out := append([]byte{}, current...)
	return fmt.Appendf(out, "\n計測ラウンド %d の追記。\n", round)
}
