package project

import (
	"reflect"
	"strings"
	"testing"
)

type blockView struct {
	Kind    DocumentBlockKind
	Text    string
	Line    int
	ImageID int64
}

func viewBlocks(blocks []DocumentBlock) []blockView {
	out := make([]blockView, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, blockView{Kind: b.Kind, Text: b.Text, Line: b.StartLine, ImageID: b.ImageID})
	}
	return out
}

func TestImageBlocks(t *testing.T) {
	t.Run("images follow their paragraph in order and alt text leaves the paragraph", func(t *testing.T) {
		body := "# Title ![logo](docs/logo.png)\n\n" +
			"Intro ![shot](docs/shot.jpg) middle ![badge](https://img.shields.io/x.svg) end ![second](docs/b.gif)\n\n" +
			"![banner](docs/banner.png)\n\n" +
			"- item ![li](docs/li.webp)\n" +
			"- [ ] task ![tk](docs/tk.png)\n"
		doc := DocumentRecord{
			ID:           1,
			RelativePath: "README.md",
			Body:         body,
			Images: map[string]int64{
				"docs/logo.png": 1, "docs/shot.jpg": 2, "docs/b.gif": 3, "docs/banner.png": 4,
				"docs/li.webp": 5, "docs/tk.png": 6,
			},
			Tasks: []TaskRecord{{DocumentID: 1, MarkerOffset: 1, Label: "task"}},
		}
		got := viewBlocks(ParseDocumentBlocks(doc))
		want := []blockView{
			{Kind: BlockKindHeading, Text: "Title", Line: 1},
			{Kind: BlockKindImage, Text: "logo", Line: 1, ImageID: 1},
			{Kind: BlockKindParagraph, Text: "Intro  middle  end", Line: 3},
			{Kind: BlockKindImage, Text: "shot", Line: 3, ImageID: 2},
			{Kind: BlockKindImage, Text: "second", Line: 3, ImageID: 3},
			{Kind: BlockKindImage, Text: "banner", Line: 5, ImageID: 4},
			{Kind: BlockKindListItem, Text: "item", Line: 7},
			{Kind: BlockKindImage, Text: "li", Line: 7, ImageID: 5},
			{Kind: BlockKindTask, Text: "task", Line: 8},
			{Kind: BlockKindImage, Text: "tk", Line: 8, ImageID: 6},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("blocks =\n%+v\nwant\n%+v", got, want)
		}
	})

	t.Run("external images appear nowhere including inside links", func(t *testing.T) {
		body := "[![build](https://ci.example.com/badge.png)](https://ci.example.com) " +
			"![cov](http://cov.example.com/c.png) ![d](data:image/png;base64,AAAA)\n\n" +
			"Text after badges\n"
		blocks := ParseDocumentBlocks(DocumentRecord{ID: 2, RelativePath: "README.md", Body: body})
		for _, b := range blocks {
			if b.Kind == BlockKindImage || strings.Contains(b.Text, "build") || strings.Contains(b.Text, "cov") ||
				strings.Contains(b.Text, "example.com") {
				t.Fatalf("external image leaked into block %+v", b)
			}
		}
		if got := viewBlocks(blocks); !reflect.DeepEqual(got, []blockView{{Kind: BlockKindParagraph, Text: "Text after badges", Line: 3}}) {
			t.Fatalf("blocks = %+v", got)
		}
	})

	t.Run("local image inside a link becomes an image block without the link", func(t *testing.T) {
		body := "[![logo](../assets/logo.png)](https://example.com) see docs\n"
		doc := DocumentRecord{ID: 3, RelativePath: "docs/guide.md", Body: body, Images: map[string]int64{"assets/logo.png": 9}}
		got := viewBlocks(ParseDocumentBlocks(doc))
		want := []blockView{
			{Kind: BlockKindParagraph, Text: "see docs", Line: 1},
			{Kind: BlockKindImage, Text: "logo", Line: 1, ImageID: 9},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("blocks = %+v, want %+v", got, want)
		}
	})

	t.Run("images that cannot be shown keep their alt text", func(t *testing.T) {
		body := "![outside](../../x.png) ![vector](logo.svg) ![drive](C:/x.png) ![unindexed](docs/new.png)\n"
		got := viewBlocks(ParseDocumentBlocks(DocumentRecord{ID: 4, RelativePath: "docs/a.md", Body: body}))
		want := []blockView{{Kind: BlockKindParagraph, Text: "outside vector drive unindexed", Line: 1}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("blocks = %+v, want %+v", got, want)
		}
	})

	t.Run("paragraph of only an image yields just the image block", func(t *testing.T) {
		got := viewBlocks(ParseDocumentBlocks(DocumentRecord{
			ID: 5, RelativePath: "README.md", Body: "intro\n\n![](/a.png)\n", Images: map[string]int64{"a.png": 7},
		}))
		want := []blockView{
			{Kind: BlockKindParagraph, Text: "intro", Line: 1},
			{Kind: BlockKindImage, Text: "", Line: 3, ImageID: 7},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("blocks = %+v, want %+v", got, want)
		}
	})
}
