package project

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"tenkyu/internal/features/scan"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/uncworker"
)

// SQLiteRepository queries indexed roots, projects, documents, and tasks from SQLite.
type SQLiteRepository struct {
	db *db.DB
}

// NewSQLiteRepository constructs a SQLiteRepository backed by database.
func NewSQLiteRepository(database *db.DB) *SQLiteRepository {
	return &SQLiteRepository{db: database}
}

// ListRoots returns all registered roots ordered by environment and display path.
func (r *SQLiteRepository) ListRoots(ctx context.Context) ([]RootRecord, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	rows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT id, display_path, environment, scan_state
		 FROM roots
		 ORDER BY environment ASC, display_path ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []RootRecord{}
	for rows.Next() {
		var rec RootRecord
		var envStr, stateStr string
		if err := rows.Scan(&rec.ID, &rec.DisplayPath, &envStr, &stateStr); err != nil {
			return nil, err
		}
		rec.Environment = scan.Environment(envStr)
		rec.ScanState = scan.ScanState(stateStr)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// projectSummarySelect takes progress, last update and Git from the representative worktree (spec 003).
const projectSummarySelect = `
SELECT
	p.id,
	p.root_id,
	r.display_path,
	p.root_path,
	r.environment,
	r.scan_state,
	p.name,
	p.summary,
	p.tech_stack,
	(SELECT MAX(d.mtime_ns) FROM documents d WHERE d.worktree_id = w.id) AS max_mtime_ns,
	w.git_branch,
	w.last_commit_at,
	w.last_commit_msg,
	w.git_missing_reason,
	COALESCE((SELECT SUM(CASE WHEN t.done = 1 THEN 1 ELSE 0 END)
	          FROM tasks t
	          JOIN documents d ON d.id = t.document_id
	          WHERE d.worktree_id = w.id), 0) AS completed_tasks,
	COALESCE((SELECT COUNT(*)
	          FROM tasks t
	          JOIN documents d ON d.id = t.document_id
	          WHERE d.worktree_id = w.id), 0) AS total_tasks,
	p.indexed_at,
	COALESCE(w.root_path, p.root_path),
	(SELECT COUNT(*) FROM worktrees wc WHERE wc.project_id = p.id) AS worktree_count,
	w.phases_completed,
	w.phases_total,
	p.preset,
	p.origin_url,
	w.icon_image_id,
	w.banner_image_id
FROM projects p
JOIN roots r ON r.id = p.root_id
LEFT JOIN worktrees w ON w.project_id = p.id AND w.is_representative = 1`

// ListProjects returns all indexed projects with aggregated document mtime and task counts.
func (r *SQLiteRepository) ListProjects(ctx context.Context) ([]ProjectRecord, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	rows, err := r.db.SQL().QueryContext(
		ctx,
		projectSummarySelect+` ORDER BY LOWER(p.name) ASC, p.name ASC, p.id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []ProjectRecord{}
	for rows.Next() {
		rec, err := scanProjectRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetProject returns one indexed project by ID, reporting false when absent.
func (r *SQLiteRepository) GetProject(ctx context.Context, id string) (ProjectRecord, bool, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return ProjectRecord{}, false, errors.New("database is not initialized")
	}
	row := r.db.SQL().QueryRowContext(ctx, projectSummarySelect+` WHERE p.id = ?`, id)
	rec, err := scanProjectRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectRecord{}, false, nil
	}
	if err != nil {
		return ProjectRecord{}, false, err
	}
	return rec, true, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProjectRecord(scanner rowScanner) (ProjectRecord, error) {
	var (
		rec           ProjectRecord
		envStr        string
		stateStr      string
		techStackJSON string
		maxMtimeNS    sql.NullInt64
		gitBranch     sql.NullString
		lastCommitAt  sql.NullString
		lastCommitMsg sql.NullString
		missingReason sql.NullString
		phasesDone    sql.NullInt64
		phasesTotal   sql.NullInt64
		preset        sql.NullString
		originURL     sql.NullString
		iconID        sql.NullInt64
		bannerID      sql.NullInt64
	)
	err := scanner.Scan(
		&rec.ID,
		&rec.RootID,
		&rec.RootDisplayPath,
		&rec.RootPath,
		&envStr,
		&stateStr,
		&rec.Name,
		&rec.Summary,
		&techStackJSON,
		&maxMtimeNS,
		&gitBranch,
		&lastCommitAt,
		&lastCommitMsg,
		&missingReason,
		&rec.CompletedTasks,
		&rec.TotalTasks,
		&rec.IndexedAt,
		&rec.DocumentRootPath,
		&rec.WorktreeCount,
		&phasesDone,
		&phasesTotal,
		&preset,
		&originURL,
		&iconID,
		&bannerID,
	)
	if err != nil {
		return ProjectRecord{}, err
	}
	rec.IconImageID = nullInt64Ptr(iconID)
	rec.BannerImageID = nullInt64Ptr(bannerID)
	rec.PhasesCompleted = nullIntPtr(phasesDone)
	rec.PhasesTotal = nullIntPtr(phasesTotal)
	rec.Preset = preset.String
	rec.OriginURL = nullStrPtr(originURL)
	rec.Environment = scan.Environment(envStr)
	rec.RootScanState = scan.ScanState(stateStr)
	if maxMtimeNS.Valid {
		v := maxMtimeNS.Int64
		rec.MaxMtimeNS = &v
	}
	rec.GitBranch = nullStrPtr(gitBranch)
	rec.LastCommitAt = nullStrPtr(lastCommitAt)
	rec.LastCommitMsg = nullStrPtr(lastCommitMsg)
	if missingReason.Valid {
		reason := scan.GitMissingReason(missingReason.String)
		rec.GitMissingReason = &reason
	}
	if techStackJSON != "" {
		var stack []string
		if err := json.Unmarshal([]byte(techStackJSON), &stack); err != nil {
			return ProjectRecord{}, err
		}
		rec.TechStack = stack
	}
	return rec, nil
}

func nullStrPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func nullInt64Ptr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func nullIntPtr(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

// ListWorktrees returns the worktrees of projectID with per-worktree task counts in name order.
func (r *SQLiteRepository) ListWorktrees(ctx context.Context, projectID string) ([]WorktreeRecord, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	rows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT w.name, w.root_path, w.head_branch, w.is_representative,
		        w.git_branch, w.last_commit_at, w.last_commit_msg, w.git_missing_reason,
		        COALESCE((SELECT SUM(CASE WHEN t.done = 1 THEN 1 ELSE 0 END)
		                  FROM tasks t JOIN documents d ON d.id = t.document_id
		                  WHERE d.worktree_id = w.id), 0),
		        COALESCE((SELECT COUNT(*)
		                  FROM tasks t JOIN documents d ON d.id = t.document_id
		                  WHERE d.worktree_id = w.id), 0),
		        w.phases_completed, w.phases_total, w.icon_image_id, w.banner_image_id
		 FROM worktrees w
		 WHERE w.project_id = ?
		 ORDER BY w.name ASC, w.id ASC`,
		projectID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []WorktreeRecord{}
	for rows.Next() {
		var (
			rec                                              WorktreeRecord
			headBranch, gitBranch, commitAt, commitMsg, miss sql.NullString
			repInt                                           int
			phasesDone, phasesTotal, iconID, bannerID        sql.NullInt64
		)
		if err := rows.Scan(&rec.Name, &rec.RootPath, &headBranch, &repInt,
			&gitBranch, &commitAt, &commitMsg, &miss, &rec.CompletedTasks, &rec.TotalTasks,
			&phasesDone, &phasesTotal, &iconID, &bannerID); err != nil {
			return nil, err
		}
		rec.IconImageID = nullInt64Ptr(iconID)
		rec.BannerImageID = nullInt64Ptr(bannerID)
		rec.PhasesCompleted = nullIntPtr(phasesDone)
		rec.PhasesTotal = nullIntPtr(phasesTotal)
		rec.HeadBranch = nullStrPtr(headBranch)
		rec.IsRepresentative = repInt != 0
		rec.GitBranch = nullStrPtr(gitBranch)
		rec.LastCommitAt = nullStrPtr(commitAt)
		rec.LastCommitMsg = nullStrPtr(commitMsg)
		if miss.Valid {
			reason := scan.GitMissingReason(miss.String)
			rec.GitMissingReason = &reason
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListProjectDocuments returns the documents of the named worktree of projectID in relative-path order.
func (r *SQLiteRepository) ListProjectDocuments(ctx context.Context, projectID, worktree string) ([]DocumentRecord, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return nil, errors.New("database is not initialized")
	}
	docRows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT d.id, d.project_id, d.relative_path, d.mtime_ns, d.revision, d.body, d.headings_json,
		        CASE WHEN pu.document_id IS NOT NULL THEN 1 ELSE 0 END AS update_pending
		 FROM documents d
		 JOIN worktrees w ON w.id = d.worktree_id AND w.project_id = d.project_id
		 LEFT JOIN pending_updates pu ON pu.document_id = d.id
		 WHERE d.project_id = ? AND w.name = ?
		 ORDER BY d.relative_path ASC, d.id ASC`,
		projectID, worktree,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = docRows.Close() }()

	docs := []DocumentRecord{}
	docIndexByID := make(map[int64]int)
	for docRows.Next() {
		var (
			doc          DocumentRecord
			headingsJSON string
			pendingInt   int
		)
		if err := docRows.Scan(
			&doc.ID,
			&doc.ProjectID,
			&doc.RelativePath,
			&doc.MtimeNS,
			&doc.Revision,
			&doc.Body,
			&headingsJSON,
			&pendingInt,
		); err != nil {
			return nil, err
		}
		if headingsJSON != "" {
			if err := json.Unmarshal([]byte(headingsJSON), &doc.Headings); err != nil {
				return nil, err
			}
		}
		doc.UpdatePending = pendingInt != 0
		docIndexByID[doc.ID] = len(docs)
		docs = append(docs, doc)
	}
	if err := docRows.Err(); err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return docs, nil
	}

	taskRows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT t.document_id, t.marker_offset, t.label, t.done
		 FROM tasks t
		 JOIN documents d ON d.id = t.document_id
		 JOIN worktrees w ON w.id = d.worktree_id AND w.project_id = d.project_id
		 WHERE d.project_id = ? AND w.name = ?
		 ORDER BY t.document_id ASC, t.marker_offset ASC`,
		projectID, worktree,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = taskRows.Close() }()

	for taskRows.Next() {
		var (
			task    TaskRecord
			doneInt int
		)
		if err := taskRows.Scan(&task.DocumentID, &task.MarkerOffset, &task.Label, &doneInt); err != nil {
			return nil, err
		}
		task.Done = doneInt != 0
		if idx, ok := docIndexByID[task.DocumentID]; ok {
			docs[idx].Tasks = append(docs[idx].Tasks, task)
		}
	}
	if err := taskRows.Err(); err != nil {
		return nil, err
	}
	if err := r.attachDocumentImages(ctx, projectID, worktree, docs, docIndexByID); err != nil {
		return nil, err
	}
	return docs, nil
}

func (r *SQLiteRepository) attachDocumentImages(ctx context.Context, projectID, worktree string, docs []DocumentRecord, docIndexByID map[int64]int) error {
	rows, err := r.db.SQL().QueryContext(
		ctx,
		`SELECT di.document_id, i.rel_path, i.id
		 FROM document_images di
		 JOIN images i ON i.id = di.image_id
		 JOIN documents d ON d.id = di.document_id
		 JOIN worktrees w ON w.id = d.worktree_id AND w.project_id = d.project_id
		 WHERE d.project_id = ? AND w.name = ?
		 ORDER BY di.document_id ASC, di.ord ASC`,
		projectID, worktree,
	)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			docID, imageID int64
			relPath        string
		)
		if err := rows.Scan(&docID, &relPath, &imageID); err != nil {
			return err
		}
		idx, ok := docIndexByID[docID]
		if !ok {
			continue
		}
		if docs[idx].Images == nil {
			docs[idx].Images = make(map[string]int64)
		}
		docs[idx].Images[relPath] = imageID
	}
	return rows.Err()
}

// LocateImage loads an image's root and worktree and rejects rows whose worktree path disagrees with its key.
func (r *SQLiteRepository) LocateImage(ctx context.Context, imageID int64) (ImageLocation, bool, error) {
	if r == nil || r.db == nil || r.db.SQL() == nil {
		return ImageLocation{}, false, errors.New("database is not initialized")
	}
	var (
		loc                       ImageLocation
		wtRootPath, wtKey, envStr string
	)
	err := r.db.SQL().QueryRowContext(
		ctx,
		`SELECT i.rel_path, w.root_path, w.path_key, r.display_path, r.path_key, r.environment
		 FROM images i
		 JOIN worktrees w ON w.id = i.worktree_id
		 JOIN projects p ON p.id = w.project_id
		 JOIN roots r ON r.id = p.root_id
		 WHERE i.id = ?`,
		imageID,
	).Scan(&loc.RelPath, &wtRootPath, &wtKey, &loc.Root.Path, &loc.Root.Key, &envStr)
	if errors.Is(err, sql.ErrNoRows) {
		return ImageLocation{}, false, nil
	}
	if err != nil {
		return ImageLocation{}, false, err
	}
	loc.Root.Environment = scan.Environment(envStr)
	rel, ok := worktreeRelPath(loc.Root, wtRootPath, wtKey)
	if !ok {
		return ImageLocation{}, false, nil
	}
	loc.WorktreeRelPath = rel
	return loc, true, nil
}

func worktreeRelPath(root scan.Root, wtRootPath, wtKey string) (string, bool) {
	rest, ok := strings.CutPrefix(wtRootPath, root.Path)
	if !ok {
		return "", false
	}
	if rest != "" && !strings.HasSuffix(root.Path, `\`) {
		if rest, ok = strings.CutPrefix(rest, `\`); !ok {
			return "", false
		}
	}
	rel := strings.ReplaceAll(rest, `\`, "/")
	if _, key := scan.ProjectPathAndKey(root, rel); key != wtKey {
		return "", false
	}
	return rel, true
}

// imageReadTimeout bounds opening the root and reading one image for GetImage.
const imageReadTimeout = 10 * time.Second

// RootImageReader reads images through a RootSession so the scan's boundary checks apply (ADR-014).
type RootImageReader struct {
	opener scan.RootOpener
}

// NewRootImageReader returns a reader that opens one root session per image.
func NewRootImageReader(opener scan.RootOpener) *RootImageReader {
	return &RootImageReader{opener: opener}
}

// ReadImage opens loc.Root and reads the image at its root-relative path.
func (r *RootImageReader) ReadImage(ctx context.Context, loc ImageLocation) (scan.FileReadResult, error) {
	if r == nil || r.opener == nil {
		return scan.FileReadResult{}, ErrImageOffline
	}
	ctx, cancel := context.WithTimeout(ctx, imageReadTimeout)
	defer cancel()
	session, err := r.opener.OpenRoot(ctx, loc.Root)
	if err != nil {
		return scan.FileReadResult{}, fmt.Errorf("%w: %v", ErrImageOffline, err)
	}
	imageReader, ok := session.(scan.ImageReader)
	if !ok {
		_ = session.Close(true, "image_read_unsupported")
		return scan.FileReadResult{}, ErrImageOffline
	}
	relPath := loc.RelPath
	if loc.WorktreeRelPath != "" {
		relPath = loc.WorktreeRelPath + "/" + loc.RelPath
	}
	res, err := imageReader.ReadImage(ctx, relPath)
	if err != nil {
		_ = session.Close(true, "image_read_failed")
		if errors.Is(err, scan.ErrSessionFatal) || ctx.Err() != nil {
			return scan.FileReadResult{}, fmt.Errorf("%w: %v", ErrImageOffline, err)
		}
		return scan.FileReadResult{}, fmt.Errorf("%w: %v", ErrImageNotFound, err)
	}
	_ = session.Close(false, "")
	return res, nil
}

// ParseDocumentBlocks parses the stored Markdown body via goldmark into safe blocks with 1-based line ranges.
func ParseDocumentBlocks(doc DocumentRecord) []DocumentBlock {
	raw := []byte(doc.Body)
	if len(raw) == 0 {
		return []DocumentBlock{}
	}

	lineStarts := computeLineStarts(raw)
	md := goldmark.New(goldmark.WithExtensions(extension.TaskList))
	root := md.Parser().Parse(text.NewReader(raw))

	b := &blockBuilder{
		docID:       doc.ID,
		docRelPath:  doc.RelativePath,
		images:      doc.Images,
		raw:         raw,
		lineStarts:  lineStarts,
		totalLines:  len(lineStarts),
		storedTasks: doc.Tasks,
		blocks:      []DocumentBlock{},
	}
	b.walkChildren(root)
	return b.blocks
}

type blockBuilder struct {
	docID       int64
	docRelPath  string
	images      map[string]int64
	pending     []DocumentBlock
	raw         []byte
	lineStarts  []int
	totalLines  int
	storedTasks []TaskRecord
	taskIdx     int
	searchPos   int
	blocks      []DocumentBlock
}

func (b *blockBuilder) walkChildren(parent ast.Node) {
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		b.visit(child)
	}
}

func (b *blockBuilder) visit(node ast.Node) {
	switch n := node.(type) {
	case *ast.HTMLBlock, *ast.RawHTML:
		return
	case *ast.Heading:
		startLine, endLine := b.lineRangeFromSegments(n.Lines())
		if startLine == 0 {
			startLine, endLine = b.fallbackLineAfter("#")
		}
		b.advanceSearchPos(endLine)
		b.blocks = append(b.blocks, DocumentBlock{
			Kind:      BlockKindHeading,
			Text:      strings.TrimSpace(b.inlineText(n)),
			StartLine: startLine,
			EndLine:   endLine,
			Level:     n.Level,
		})
		b.flushImages(startLine)
	case *ast.Paragraph, *ast.TextBlock:
		startLine, endLine := b.lineRangeFromSegments(n.Lines())
		b.advanceSearchPos(endLine)
		txt := strings.TrimSpace(b.inlineText(n))
		if txt != "" {
			b.blocks = append(b.blocks, DocumentBlock{
				Kind:      BlockKindParagraph,
				Text:      txt,
				StartLine: startLine,
				EndLine:   endLine,
			})
		}
		b.flushImages(startLine)
	case *ast.FencedCodeBlock:
		startLine, endLine := b.fencedCodeLineRange(n)
		b.advanceSearchPos(endLine)
		b.blocks = append(b.blocks, DocumentBlock{
			Kind:      BlockKindCode,
			Text:      collectCodeText(n.Lines(), b.raw),
			StartLine: startLine,
			EndLine:   endLine,
		})
	case *ast.CodeBlock:
		startLine, endLine := b.lineRangeFromSegments(n.Lines())
		b.advanceSearchPos(endLine)
		b.blocks = append(b.blocks, DocumentBlock{
			Kind:      BlockKindCode,
			Text:      collectCodeText(n.Lines(), b.raw),
			StartLine: startLine,
			EndLine:   endLine,
		})
	case *ast.ListItem:
		b.visitListItem(n)
	default:
		b.walkChildren(node)
	}
}

func (b *blockBuilder) visitListItem(item *ast.ListItem) {
	first := item.FirstChild()
	if first == nil {
		return
	}
	if first.Kind() == ast.KindTextBlock || first.Kind() == ast.KindParagraph {
		startLine, endLine := b.lineRangeFromSegments(first.Lines())
		b.advanceSearchPos(endLine)
		if cb, ok := first.FirstChild().(*extast.TaskCheckBox); ok {
			done := cb.IsChecked
			var offset *int64
			if b.taskIdx < len(b.storedTasks) {
				stored := b.storedTasks[b.taskIdx]
				b.taskIdx++
				done = stored.Done
				offsetVal := stored.MarkerOffset
				offset = &offsetVal
			}
			doneCopy := done
			b.blocks = append(b.blocks, DocumentBlock{
				Kind:         BlockKindTask,
				Text:         strings.TrimSpace(b.siblingText(cb.NextSibling())),
				StartLine:    startLine,
				EndLine:      endLine,
				DocumentID:   b.docID,
				Done:         &doneCopy,
				MarkerOffset: offset,
			})
		} else {
			b.blocks = append(b.blocks, DocumentBlock{
				Kind:      BlockKindListItem,
				Text:      strings.TrimSpace(b.inlineText(first)),
				StartLine: startLine,
				EndLine:   endLine,
			})
		}
		b.flushImages(startLine)
		for sibling := first.NextSibling(); sibling != nil; sibling = sibling.NextSibling() {
			b.visit(sibling)
		}
		return
	}
	b.walkChildren(item)
}

func (b *blockBuilder) lineRangeFromSegments(lines *text.Segments) (int, int) {
	if lines == nil || lines.Len() == 0 {
		return 0, 0
	}
	first := lines.At(0)
	last := lines.At(lines.Len() - 1)
	startLine := lineOfOffset(b.lineStarts, first.Start)
	endPos := last.Stop
	if endPos > last.Start {
		endPos--
		for endPos > last.Start && (b.raw[endPos] == '\n' || b.raw[endPos] == '\r') {
			endPos--
		}
	}
	endLine := lineOfOffset(b.lineStarts, endPos)
	if endLine < startLine {
		endLine = startLine
	}
	return startLine, endLine
}

func (b *blockBuilder) fencedCodeLineRange(n *ast.FencedCodeBlock) (int, int) {
	if n.Lines().Len() > 0 {
		startLine, endLine := b.lineRangeFromSegments(n.Lines())
		if startLine > 1 {
			startLine--
		}
		if b.lineHasFencePrefix(endLine + 1) {
			endLine++
		}
		return startLine, endLine
	}
	if n.Info != nil && n.Info.Segment.Start > 0 {
		startLine := lineOfOffset(b.lineStarts, n.Info.Segment.Start)
		endLine := startLine
		if b.lineHasFencePrefix(startLine + 1) {
			endLine = startLine + 1
		}
		return startLine, endLine
	}
	startLine, endLine := b.fallbackLineAfter("```")
	if b.lineHasFencePrefix(startLine + 1) {
		endLine = startLine + 1
	}
	return startLine, endLine
}

func (b *blockBuilder) lineHasFencePrefix(line int) bool {
	if line < 1 || line > b.totalLines {
		return false
	}
	start := b.lineStarts[line-1]
	end := len(b.raw)
	if line < b.totalLines {
		end = b.lineStarts[line]
	}
	trimmed := strings.TrimSpace(string(b.raw[start:end]))
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

func (b *blockBuilder) fallbackLineAfter(token string) (int, int) {
	if b.searchPos < len(b.raw) {
		if idx := bytes.Index(b.raw[b.searchPos:], []byte(token)); idx >= 0 {
			line := lineOfOffset(b.lineStarts, b.searchPos+idx)
			return line, line
		}
	}
	line := lineOfOffset(b.lineStarts, b.searchPos)
	return line, line
}

func (b *blockBuilder) advanceSearchPos(endLine int) {
	if endLine >= 1 && endLine < b.totalLines {
		nextStart := b.lineStarts[endLine]
		if nextStart > b.searchPos {
			b.searchPos = nextStart
		}
	}
}

func collectCodeText(lines *text.Segments, raw []byte) string {
	if lines == nil || lines.Len() == 0 {
		return ""
	}
	var b strings.Builder
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(raw))
	}
	return strings.TrimRight(b.String(), "\r\n")
}

func computeLineStarts(raw []byte) []int {
	starts := []int{0}
	for i, b := range raw {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func lineOfOffset(starts []int, offset int) int {
	if offset <= 0 || len(starts) == 0 {
		return 1
	}
	idx := sort.Search(len(starts), func(i int) bool {
		return starts[i] > offset
	})
	if idx < 1 {
		return 1
	}
	return idx
}

func (b *blockBuilder) inlineText(parent ast.Node) string {
	if parent == nil {
		return ""
	}
	return b.siblingText(parent.FirstChild())
}

func (b *blockBuilder) siblingText(first ast.Node) string {
	var sb strings.Builder
	for child := first; child != nil; child = child.NextSibling() {
		b.writeInline(&sb, child)
	}
	return sb.String()
}

// writeInline drops the alt text of local and external images; local ones are queued as image blocks (spec 005).
func (b *blockBuilder) writeInline(sb *strings.Builder, node ast.Node) {
	img, ok := node.(*ast.Image)
	if !ok {
		writeInlineNode(sb, node, b.raw, b.writeInline)
		return
	}
	rel, kind := scan.ResolveImageRef(b.docRelPath, string(img.Destination))
	imageID, indexed := b.images[rel]
	switch {
	case kind == scan.ImageRefExternal:
		return
	case kind == scan.ImageRefLocal && indexed:
		var alt strings.Builder
		writeInlineNode(&alt, img, b.raw, b.writeInline)
		b.pending = append(b.pending, DocumentBlock{
			Kind:      BlockKindImage,
			Text:      strings.TrimSpace(alt.String()),
			StartLine: b.imageLine(img),
			ImageID:   imageID,
		})
	default:
		writeInlineNode(sb, img, b.raw, b.writeInline)
	}
}

func (b *blockBuilder) imageLine(img *ast.Image) int {
	for child := img.FirstChild(); child != nil; child = child.FirstChild() {
		if txt, ok := child.(*ast.Text); ok {
			return lineOfOffset(b.lineStarts, txt.Segment.Start)
		}
	}
	return 0
}

// flushImages appends the images queued while reading a block's text right after that block.
func (b *blockBuilder) flushImages(blockLine int) {
	for _, img := range b.pending {
		if img.StartLine == 0 {
			img.StartLine = blockLine
		}
		img.EndLine = img.StartLine
		b.blocks = append(b.blocks, img)
	}
	b.pending = nil
}

func writeInlineNode(b *strings.Builder, node ast.Node, raw []byte, writeChild func(*strings.Builder, ast.Node)) {
	switch n := node.(type) {
	case *ast.Text:
		b.Write(n.Segment.Value(raw))
		if n.SoftLineBreak() || n.HardLineBreak() {
			b.WriteByte(' ')
		}
	case *ast.String:
		b.Write(n.Value)
	case *ast.AutoLink:
		b.Write(n.Label(raw))
	case *ast.RawHTML:
		return
	default:
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			writeChild(b, child)
		}
	}
}

// capabilityProbeTimeout bounds one worker round trip for a WSL capability check.
const capabilityProbeTimeout = 5 * time.Second

type capabilityProbe func(ctx context.Context, root pathguard.Path, relPath string) (uncworker.StatResult, error)

// WorkerEditCapabilityChecker judges WSL documents through a UNC worker (ADR-004, design 02 §5).
type WorkerEditCapabilityChecker struct {
	probe capabilityProbe
}

// NewWorkerEditCapabilityChecker starts one worker per check with opts and asks it for the capability.
func NewWorkerEditCapabilityChecker(opts uncworker.ClientOptions) *WorkerEditCapabilityChecker {
	return &WorkerEditCapabilityChecker{probe: func(ctx context.Context, root pathguard.Path, relPath string) (uncworker.StatResult, error) {
		client, err := uncworker.StartClient(ctx, root, opts)
		if err != nil {
			return uncworker.StatResult{}, err
		}
		defer func() { _ = client.Close() }()
		return client.Stat(ctx, relPath)
	}}
}

// CheckEditCapability keeps Windows rules and fails closed for WSL unless the worker allows editing.
func (c *WorkerEditCapabilityChecker) CheckEditCapability(ctx context.Context, target EditCapabilityTarget) EditCapability {
	if target.Environment != scan.EnvironmentWSL2 {
		return DefaultEditCapabilityChecker{}.CheckEditCapability(ctx, target)
	}
	root, relPath, ok := workerTargetPath(target)
	if !ok {
		return deniedCapability(EditReasonBoundaryCheckFailed)
	}
	probeCtx, cancel := context.WithTimeout(ctx, capabilityProbeTimeout)
	defer cancel()
	stat, err := c.probe(probeCtx, root, relPath)
	if err != nil {
		if code, ok := uncworker.CapabilityReason(err); ok {
			return deniedCapability(mapWorkerReason(code))
		}
		return deniedCapability(EditReasonBoundaryCheckFailed)
	}
	if stat.Capability == nil {
		return deniedCapability(EditReasonBoundaryCheckFailed)
	}
	if stat.Capability.Editable {
		return EditCapability{Editable: true}
	}
	return deniedCapability(mapWorkerReason(stat.Capability.ReasonCode))
}

func workerTargetPath(target EditCapabilityTarget) (pathguard.Path, string, bool) {
	root, err := pathguard.ParsePath(target.RootPath)
	if err != nil || root.Environment != pathguard.EnvironmentWSL2 {
		return pathguard.Path{}, "", false
	}
	projectPath, err := pathguard.ParsePath(target.ProjectPath)
	if err != nil || !root.Contains(projectPath) {
		return pathguard.Path{}, "", false
	}
	projectRel := strings.Trim(projectPath.Key[len(root.Key):], `\`)
	docRel := strings.ReplaceAll(target.RelativePath, "/", `\`)
	if strings.TrimSpace(docRel) == "" {
		return pathguard.Path{}, "", false
	}
	if projectRel == "" {
		return root, docRel, true
	}
	return root, projectRel + `\` + docRel, true
}

func mapWorkerReason(code uncworker.ReasonCode) EditReasonCode {
	switch code {
	case uncworker.ReasonAttributesUnavailable:
		return EditReasonAttributesUnavailable
	case uncworker.ReasonAttributesMissing:
		return EditReasonAttributesMissing
	case uncworker.ReasonConfigurationNotAllowlisted:
		return EditReasonConfigurationNotAllowlisted
	default:
		return EditReasonBoundaryCheckFailed
	}
}

func deniedCapability(code EditReasonCode) EditCapability {
	return EditCapability{Editable: false, ReasonCode: &code}
}
