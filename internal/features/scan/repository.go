package scan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tailscale/hujson"
	"golang.org/x/sys/windows"
	"tenkyu/internal/shared/db"
	"tenkyu/internal/shared/pathguard"
	"tenkyu/internal/shared/uncworker"
)

const (
	configDirName  = "tenkyu"
	configFileName = "config.jsonc"
	configPathEnv  = "TENKYU_CONFIG_PATH"
	initialConfig  = "{\"version\":1,\"roots\":[]}\n"
)

type configFile struct {
	Version int      `json:"version"`
	Roots   []string `json:"roots"`
}

// DefaultConfigPath returns the per-user config.jsonc location. Tests and
// isolated runs may override it with TENKYU_CONFIG_PATH.
func DefaultConfigPath() (string, error) {
	if path := os.Getenv(configPathEnv); path != "" {
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configDirName, configFileName), nil
}

// NewFileConfigLoader returns a ConfigLoader that reads and validates path.
func NewFileConfigLoader(path string) ConfigLoader {
	return func() (Config, error) {
		return Load(path)
	}
}

// Load reads and validates a config.jsonc file.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return ParseConfig(data)
}

// ParseConfig validates JSONC v1 bytes.
func ParseConfig(data []byte) (Config, error) {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	value, err := hujson.Parse(data)
	if err != nil {
		return Config{}, &ConfigError{Kind: ConfigErrorSyntax, Index: -1, OtherIndex: -1, Err: err}
	}
	value.Standardize()
	var file configFile
	if err := json.Unmarshal(value.Pack(), &file); err != nil {
		return Config{}, &ConfigError{Kind: ConfigErrorSyntax, Index: -1, OtherIndex: -1, Err: err}
	}
	return NewConfig(file.Version, file.Roots, parseRoot)
}

func parseRoot(raw string) (Root, error) {
	path, err := pathguard.ParsePath(raw)
	if err != nil {
		return Root{}, err
	}
	return Root{
		Path:        path.Path,
		Environment: Environment(path.Environment),
		Key:         path.Key,
	}, nil
}

// LoadOrInit loads path, creating an empty v1 config when it does not exist.
// The boolean result reports whether the initial file was created.
func LoadOrInit(path string) (Config, bool, error) {
	config, err := Load(path)
	if err == nil {
		return config, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, err
	}
	if err := SaveInitial(path); err != nil {
		return Config{}, false, err
	}
	config, err = Load(path)
	if err != nil {
		return Config{}, true, err
	}
	return config, true, nil
}

// SaveInitial atomically creates an empty v1 config without replacing an
// existing file.
func SaveInitial(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	if _, err := temp.WriteString(initialConfig); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Link(tempName, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	return nil
}

// LocalFS abstracts local root resolution and directory listing for testing.
type LocalFS interface {
	ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error)
	ReadDir(dirPath string) ([]fs.DirEntry, error)
}

type osLocalFS struct{}

func (osLocalFS) ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error) {
	return pathguard.ResolveRoot(root)
}

func (osLocalFS) ReadDir(dirPath string) ([]fs.DirEntry, error) {
	return os.ReadDir(dirPath)
}

// FSRootOpenerOptions configures Windows local and WSL2 UNC root opening.
type FSRootOpenerOptions struct {
	LocalFS       LocalFS
	WorkerOptions uncworker.ClientOptions
}

// FSRootOpener opens RootSession instances for Windows local and WSL2 roots.
type FSRootOpener struct {
	localFS    LocalFS
	workerOpts uncworker.ClientOptions
}

// NewFSRootOpener creates an FSRootOpener with default OS implementations when omitted.
func NewFSRootOpener(opts FSRootOpenerOptions) *FSRootOpener {
	localFS := opts.LocalFS
	if localFS == nil {
		localFS = osLocalFS{}
	}
	return &FSRootOpener{
		localFS:    localFS,
		workerOpts: opts.WorkerOptions,
	}
}

// OpenRoot resolves root reachability and returns an isolated enumeration session.
func (o *FSRootOpener) OpenRoot(ctx context.Context, root Root) (RootSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parsed, err := pathguard.ParsePath(root.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	switch parsed.Environment {
	case pathguard.EnvironmentWindows:
		resolved, err := o.localFS.ResolveRoot(parsed)
		if err != nil {
			return nil, err
		}
		return &localRootSession{resolved: resolved, fs: o.localFS}, nil
	case pathguard.EnvironmentWSL2:
		uncCtx, cleanup := bridgeUNCContext(ctx)
		defer cleanup()
		client, err := uncworker.StartClient(uncCtx, parsed, o.workerOpts)
		if err != nil {
			return nil, err
		}
		return &wslRootSession{client: client}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported environment %q", ErrBoundary, parsed.Environment)
	}
}

type localRootSession struct {
	resolved pathguard.ResolvedRoot
	fs       LocalFS
}

func (s *localRootSession) ListDir(ctx context.Context, relDir string) ([]DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm := normalizeRelPath(relDir)
	if hasInvalidOrExcludedSegment(norm, EnvironmentWindows) {
		return nil, fmt.Errorf("%w: excluded or invalid path %q", ErrBoundary, relDir)
	}
	dirPath, err := s.resolved.Resolve(norm)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	rawEntries, err := s.fs.ReadDir(dirPath)
	if err != nil {
		return nil, err
	}
	entries := make([]DirEntry, 0, len(rawEntries))
	for _, entry := range rawEntries {
		name := entry.Name()
		if IsExcludedBranch(name, EnvironmentWindows) {
			continue
		}
		isLink := entry.Type()&fs.ModeSymlink != 0
		var size, mtimeNS int64
		if !isLink {
			info, err := entry.Info()
			if err != nil {
				return nil, err
			}
			if pathguard.IsLink(info) {
				isLink = true
			} else if !info.IsDir() {
				size = info.Size()
				mtimeNS = info.ModTime().UnixNano()
			}
		}
		entries = append(entries, DirEntry{
			Name:    name,
			IsDir:   !isLink && entry.IsDir(),
			IsLink:  isLink,
			Size:    size,
			MtimeNS: mtimeNS,
		})
	}
	return entries, nil
}

func (s *localRootSession) ReadFile(ctx context.Context, relPath string, maxBytes int64) (FileReadResult, error) {
	limit := maxBytes
	if limit <= 0 || limit > MaxDocumentBytes {
		limit = MaxDocumentBytes
	}
	return s.readBounded(ctx, relPath, limit)
}

// ReadImage reads relPath with the same boundary checks as ReadFile up to MaxImageBytes (ADR-014).
func (s *localRootSession) ReadImage(ctx context.Context, relPath string) (FileReadResult, error) {
	return s.readBounded(ctx, relPath, MaxImageBytes)
}

func (s *localRootSession) readBounded(ctx context.Context, relPath string, limit int64) (FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return FileReadResult{}, err
	}
	norm := normalizeRelPath(relPath)
	if norm == "" || hasInvalidOrExcludedSegment(norm, EnvironmentWindows) {
		return FileReadResult{}, fmt.Errorf("%w: excluded or invalid path %q", ErrBoundary, relPath)
	}
	fullPath, err := s.resolved.Resolve(norm)
	if err != nil {
		return FileReadResult{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	info, err := os.Lstat(fullPath)
	if err != nil {
		return FileReadResult{}, err
	}
	if pathguard.IsLink(info) {
		return FileReadResult{}, fmt.Errorf("%w: link %q", ErrBoundary, relPath)
	}
	if info.IsDir() {
		return FileReadResult{}, fmt.Errorf("read target %q is a directory", relPath)
	}
	data, truncated, err := readFileBounded(fullPath, limit)
	if err != nil {
		return FileReadResult{}, err
	}
	return FileReadResult{
		Data:      data,
		Size:      info.Size(),
		MtimeNS:   info.ModTime().UnixNano(),
		Truncated: truncated,
	}, nil
}

// ReadGitFile reads the regular `.git` file under relDir up to MaxWorktreeGitFileBytes (spec 003).
func (s *localRootSession) ReadGitFile(ctx context.Context, relDir string) (FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return FileReadResult{}, err
	}
	norm := normalizeRelPath(relDir)
	if norm == "" || hasInvalidOrExcludedSegment(norm, EnvironmentWindows) {
		return FileReadResult{}, fmt.Errorf("%w: excluded or invalid path %q", ErrBoundary, relDir)
	}
	fullPath, err := s.resolved.Resolve(joinRelPath(norm, gitEntryName))
	if err != nil {
		return FileReadResult{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	info, err := os.Lstat(fullPath)
	if err != nil {
		return FileReadResult{}, err
	}
	if pathguard.IsLink(info) {
		return FileReadResult{}, fmt.Errorf("%w: link %q", ErrBoundary, relDir)
	}
	if !info.Mode().IsRegular() {
		return FileReadResult{}, fmt.Errorf("git file under %q is not a regular file", relDir)
	}
	if info.Size() > MaxWorktreeGitFileBytes {
		return FileReadResult{Size: info.Size(), Truncated: true}, nil
	}
	data, truncated, err := readFileBounded(fullPath, MaxWorktreeGitFileBytes)
	if err != nil {
		return FileReadResult{}, err
	}
	return FileReadResult{Data: data, Size: info.Size(), MtimeNS: info.ModTime().UnixNano(), Truncated: truncated}, nil
}

// ReadGitConfig reads `<relDir>/.git/config` up to MaxOriginConfigBytes when `.git` is a regular directory (spec 004).
func (s *localRootSession) ReadGitConfig(ctx context.Context, relDir string) (FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return FileReadResult{}, err
	}
	norm := normalizeRelPath(relDir)
	if hasInvalidOrExcludedSegment(norm, EnvironmentWindows) {
		return FileReadResult{}, fmt.Errorf("%w: excluded or invalid path %q", ErrBoundary, relDir)
	}
	gitDirPath, err := s.resolved.Resolve(joinRelPath(norm, gitEntryName))
	if err != nil {
		return FileReadResult{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	dirInfo, err := os.Lstat(gitDirPath)
	if errors.Is(err, fs.ErrNotExist) {
		return FileReadResult{}, ErrGitConfigAbsent
	}
	if err != nil {
		return FileReadResult{}, err
	}
	if pathguard.IsLink(dirInfo) {
		return FileReadResult{}, fmt.Errorf("%w: link %q", ErrBoundary, relDir)
	}
	if !dirInfo.IsDir() {
		return FileReadResult{}, ErrGitConfigAbsent
	}
	configPath := filepath.Join(gitDirPath, gitConfigFileName)
	info, err := os.Lstat(configPath)
	if errors.Is(err, fs.ErrNotExist) {
		return FileReadResult{}, ErrGitConfigAbsent
	}
	if err != nil {
		return FileReadResult{}, err
	}
	if pathguard.IsLink(info) {
		return FileReadResult{}, fmt.Errorf("%w: link %q", ErrBoundary, relDir)
	}
	if !info.Mode().IsRegular() {
		return FileReadResult{}, ErrGitConfigAbsent
	}
	if info.Size() > MaxOriginConfigBytes {
		return FileReadResult{Size: info.Size(), Truncated: true}, nil
	}
	data, truncated, err := readFileBounded(configPath, MaxOriginConfigBytes)
	if err != nil {
		return FileReadResult{}, err
	}
	return FileReadResult{Data: data, Size: info.Size(), MtimeNS: info.ModTime().UnixNano(), Truncated: truncated}, nil
}

func (s *localRootSession) Close(bool, string) error {
	return nil
}

type wslRootSession struct {
	client *uncworker.Client
}

func (s *wslRootSession) ListDir(ctx context.Context, relDir string) ([]DirEntry, error) {
	uncCtx, cleanup := bridgeUNCContext(ctx)
	defer cleanup()
	var entries []DirEntry
	err := s.client.List(uncCtx, relDir, func(entry uncworker.ListEntry) error {
		entries = append(entries, DirEntry{
			Name:    entry.Name,
			IsDir:   entry.IsDir,
			IsLink:  false,
			Size:    entry.Size,
			MtimeNS: entry.MtimeNS,
		})
		return nil
	})
	if err != nil {
		return nil, classifyWSLError(ctx, err)
	}
	return entries, nil
}

func (s *wslRootSession) ReadFile(ctx context.Context, relPath string, maxBytes int64) (FileReadResult, error) {
	uncCtx, cleanup := bridgeUNCContext(ctx)
	defer cleanup()
	res, err := s.client.Read(uncCtx, relPath, maxBytes)
	if err != nil {
		return FileReadResult{}, classifyWSLError(ctx, err)
	}
	data, err := base64.StdEncoding.DecodeString(res.ContentBase64)
	if err != nil {
		return FileReadResult{}, fmt.Errorf("%w: decode base64: %v", ErrSessionFatal, err)
	}
	return FileReadResult{
		Data:      data,
		Size:      res.Size,
		MtimeNS:   res.MtimeNS,
		Truncated: res.Truncated,
	}, nil
}

// ReadImage asks the UNC worker for one image in chunk frames (ADR-014).
func (s *wslRootSession) ReadImage(ctx context.Context, relPath string) (FileReadResult, error) {
	uncCtx, cleanup := bridgeUNCContext(ctx)
	defer cleanup()
	res, err := s.client.ReadImage(uncCtx, relPath)
	if err != nil {
		return FileReadResult{}, classifyWSLError(ctx, err)
	}
	return FileReadResult{Data: res.Data, Size: res.Size, MtimeNS: res.MtimeNS, Truncated: res.Truncated}, nil
}

// ReadGitFile asks the UNC worker for the bounded `.git` file under relDir (spec 003).
func (s *wslRootSession) ReadGitFile(ctx context.Context, relDir string) (FileReadResult, error) {
	uncCtx, cleanup := bridgeUNCContext(ctx)
	defer cleanup()
	res, err := s.client.ReadGitFile(uncCtx, relDir)
	if err != nil {
		return FileReadResult{}, classifyWSLError(ctx, err)
	}
	data, err := base64.StdEncoding.DecodeString(res.ContentBase64)
	if err != nil {
		return FileReadResult{}, fmt.Errorf("%w: decode base64: %v", ErrSessionFatal, err)
	}
	return FileReadResult{Data: data, Size: res.Size, MtimeNS: res.MtimeNS, Truncated: res.Truncated}, nil
}

// ReadGitConfig asks the UNC worker for `<relDir>/.git/config` when `.git` is a regular directory (spec 004).
func (s *wslRootSession) ReadGitConfig(ctx context.Context, relDir string) (FileReadResult, error) {
	uncCtx, cleanup := bridgeUNCContext(ctx)
	defer cleanup()
	res, err := s.client.ReadGitConfig(uncCtx, relDir)
	if err != nil {
		var pErr *uncworker.ProtocolError
		// A worker without this operation answers boundary_unconfigured; that is no origin, not a broken session.
		if errors.As(err, &pErr) && (pErr.Code == uncworker.ErrCodeNotFound || pErr.Code == uncworker.ErrCodeBoundaryUnconfigured) {
			return FileReadResult{}, ErrGitConfigAbsent
		}
		return FileReadResult{}, classifyWSLError(ctx, err)
	}
	data, err := base64.StdEncoding.DecodeString(res.ContentBase64)
	if err != nil {
		return FileReadResult{}, fmt.Errorf("%w: decode base64: %v", ErrSessionFatal, err)
	}
	return FileReadResult{Data: data, Size: res.Size, MtimeNS: res.MtimeNS, Truncated: res.Truncated}, nil
}

func bridgeUNCContext(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		return context.Background(), func() {}
	}
	uncCtx, cancel := context.WithCancelCause(context.Background())
	mapCause := func() error {
		cause := context.Cause(ctx)
		if errors.Is(cause, ErrRootTimeout) {
			return uncworker.ErrRootTimeout
		}
		return cause
	}
	if ctx.Err() != nil {
		cancel(mapCause())
		return uncCtx, func() { cancel(nil) }
	}
	stop := context.AfterFunc(ctx, func() {
		cancel(mapCause())
	})
	return uncCtx, func() {
		stop()
		cancel(nil)
	}
}

func (s *wslRootSession) Close(abort bool, reason string) error {
	if s == nil || s.client == nil {
		return nil
	}
	if abort {
		return s.client.Abort(reason)
	}
	return s.client.Close()
}

func readFileBounded(path string, limit int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

func classifyWSLError(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrSessionFatal, err)
	}
	if errors.Is(err, uncworker.ErrUnexpectedEOF) ||
		errors.Is(err, uncworker.ErrWorkerClosed) ||
		errors.Is(err, uncworker.ErrProtocol) ||
		errors.Is(err, uncworker.ErrIDMismatch) ||
		errors.Is(err, uncworker.ErrLineTooLong) ||
		errors.Is(err, uncworker.ErrNotInitialized) {
		return fmt.Errorf("%w: %w", ErrSessionFatal, err)
	}
	var pErr *uncworker.ProtocolError
	if errors.As(err, &pErr) {
		switch pErr.Code {
		case uncworker.ErrCodeBoundaryDenied:
			return fmt.Errorf("%w: %w", ErrBoundary, err)
		case uncworker.ErrCodeNotFound, uncworker.ErrCodePermissionDenied, uncworker.ErrCodeIOError:
			return err
		}
	}
	return fmt.Errorf("%w: %w", ErrSessionFatal, err)
}

var (
	gitEnvAllowlist = []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP"}
	gitFixedArgs    = []string{"--no-pager", "-c", "core.fsmonitor=false"}
)

// GitCommandSpec defines an isolated Git subprocess invocation.
type GitCommandSpec struct {
	ExePath        string
	Dir            string
	Args           []string
	Env            []string
	Timeout        time.Duration
	MaxOutputBytes int64
}

// GitCommandResult captures bounded output and status from a Git subprocess.
type GitCommandResult struct {
	Stdout   []byte
	ExitCode int
	TimedOut bool
	Err      error
}

// GitCommandRunner executes an isolated Git command without a shell.
type GitCommandRunner interface {
	Run(ctx context.Context, spec GitCommandSpec) GitCommandResult
}

// OSGitCommandRunner runs fixed Git binaries directly via os/exec with a Clock timeout.
type OSGitCommandRunner struct {
	Clock Clock
}

// Run executes spec.ExePath directly with bounded output and timeout reaping.
func (r *OSGitCommandRunner) Run(ctx context.Context, spec GitCommandSpec) GitCommandResult {
	if err := ctx.Err(); err != nil {
		return GitCommandResult{ExitCode: -1, Err: err}
	}
	if spec.ExePath == "" || !filepath.IsAbs(spec.ExePath) {
		return GitCommandResult{ExitCode: -1, Err: errors.New("git executable path must be absolute")}
	}
	clock := r.Clock
	if clock == nil {
		clock = RealClock{}
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}
	maxOut := spec.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = MaxGitOutputBytes
	}

	cmd := exec.Command(spec.ExePath, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdoutBuf := &limitedBuffer{limit: maxOut}
	stderrBuf := &limitedBuffer{limit: maxOut}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return GitCommandResult{ExitCode: -1, Err: err}
	}

	var waitErr error
	waitDone := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()

	timer := clock.NewTimer(timeout)
	select {
	case <-waitDone:
		timer.Stop()
		if stdoutBuf.truncated || stderrBuf.truncated {
			return GitCommandResult{ExitCode: -1, Err: errors.New("git output exceeded limit")}
		}
		if waitErr == nil {
			return GitCommandResult{Stdout: stdoutBuf.buf.Bytes(), ExitCode: 0}
		}
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return GitCommandResult{Stdout: stdoutBuf.buf.Bytes(), ExitCode: exitErr.ExitCode()}
		}
		return GitCommandResult{ExitCode: -1, Err: waitErr}
	case <-timer.C():
		_ = cmd.Process.Kill()
		<-waitDone
		return GitCommandResult{ExitCode: -1, TimedOut: true, Err: context.DeadlineExceeded}
	case <-ctx.Done():
		timer.Stop()
		_ = cmd.Process.Kill()
		<-waitDone
		return GitCommandResult{ExitCode: -1, Err: ctx.Err()}
	}
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int64
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - int64(b.buf.Len())
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if int64(len(p)) > remaining {
		b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

// BuildGitEnv constructs a restricted environment from allowlisted vars and ADR-005 settings.
func BuildGitEnv(lookup func(string) (string, bool)) []string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	env := make([]string, 0, len(gitEnvAllowlist)+4)
	for _, key := range gitEnvAllowlist {
		if val, ok := lookup(key); ok && val != "" {
			env = append(env, key+"="+val)
		}
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=NUL",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
	)
	return env
}

// DefaultGitExePath resolves the fixed Program Files Git executable without searching PATH.
func DefaultGitExePath() (string, error) {
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	parsedPF, err := pathguard.ParsePath(programFiles)
	if err != nil {
		return "", err
	}
	resolvedPF, err := pathguard.ResolveRoot(parsedPF)
	if err != nil {
		return "", err
	}
	gitDir, err := resolvedPF.Resolve("Git")
	if err != nil {
		return "", err
	}
	parsedGitDir, err := pathguard.ParsePath(gitDir)
	if err != nil {
		return "", err
	}
	resolvedGitDir, err := pathguard.ResolveRoot(parsedGitDir)
	if err != nil {
		return "", err
	}
	exePath, err := resolvedGitDir.Resolve("cmd/git.exe")
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(exePath)
	if err != nil {
		return "", err
	}
	if pathguard.IsLink(info) || info.IsDir() {
		return "", fmt.Errorf("%w: invalid git executable %q", ErrBoundary, exePath)
	}
	return exePath, nil
}

// GitFS abstracts filesystem checks inside .git for testing and boundary verification.
type GitFS interface {
	Lstat(path string) (fs.FileInfo, error)
	ReadFileBounded(path string, maxBytes int64) ([]byte, error)
	ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error)
}

type osGitFS struct{}

func (osGitFS) Lstat(path string) (fs.FileInfo, error) {
	return os.Lstat(path)
}

func (osGitFS) ReadFileBounded(path string, maxBytes int64) ([]byte, error) {
	data, truncated, err := readFileBounded(path, maxBytes)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, ErrDocumentTooLarge
	}
	return data, nil
}

func (osGitFS) ResolveRoot(root pathguard.Path) (pathguard.ResolvedRoot, error) {
	return pathguard.ResolveRoot(root)
}

// LocalGitExtractorOptions configures ADR-005 Git extraction dependencies.
type LocalGitExtractorOptions struct {
	Runner         GitCommandRunner
	Clock          Clock
	Timeout        time.Duration
	GitExeResolver func() (string, error)
	LookupEnv      func(string) (string, bool)
	FS             GitFS
}

// LocalGitExtractor reads branch, commit timestamp, and subject for local Git repositories.
type LocalGitExtractor struct {
	runner         GitCommandRunner
	clock          Clock
	timeout        time.Duration
	gitExeResolver func() (string, error)
	lookupEnv      func(string) (string, bool)
	fs             GitFS
}

// NewLocalGitExtractor builds a LocalGitExtractor with production ADR-005 defaults.
func NewLocalGitExtractor(opts LocalGitExtractorOptions) *LocalGitExtractor {
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
	}
	runner := opts.Runner
	if runner == nil {
		runner = &OSGitCommandRunner{Clock: clock}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}
	gitExeResolver := opts.GitExeResolver
	if gitExeResolver == nil {
		gitExeResolver = DefaultGitExePath
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	gitFS := opts.FS
	if gitFS == nil {
		gitFS = osGitFS{}
	}
	return &LocalGitExtractor{
		runner:         runner,
		clock:          clock,
		timeout:        timeout,
		gitExeResolver: gitExeResolver,
		lookupEnv:      lookupEnv,
		fs:             gitFS,
	}
}

// ExtractGit enforces ADR-005 boundaries, checks git_stamp, and fetches Git metadata when needed.
func (e *LocalGitExtractor) ExtractGit(
	ctx context.Context,
	root Root,
	project DiscoveredProject,
	previous *GitMetadata,
) GitMetadata {
	meta, _ := e.ExtractGitWithStats(ctx, root, project, previous)
	return meta
}

// ExtractGitWithStats extracts Git metadata and reports how many Git subprocesses were invoked.
func (e *LocalGitExtractor) ExtractGitWithStats(
	ctx context.Context,
	root Root,
	project DiscoveredProject,
	previous *GitMetadata,
) (GitMetadata, GitExtractStats) {
	var stats GitExtractStats
	if root.Environment == EnvironmentWSL2 {
		return MissingGitMetadata(GitMissingWSL), stats
	}
	if ctx.Err() != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	parsedRoot, err := pathguard.ParsePath(root.Path)
	if err != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	resolvedRoot, err := e.fs.ResolveRoot(parsedRoot)
	if err != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	projectDir, err := resolvedRoot.Resolve(project.RelPath)
	if err != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	projInfo, err := e.fs.Lstat(projectDir)
	if err != nil || pathguard.IsLink(projInfo) || !projInfo.IsDir() {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}

	gitEntryPath := filepath.Join(projectDir, ".git")
	gitInfo, err := e.fs.Lstat(gitEntryPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return MissingGitMetadata(GitMissingUninitialized), stats
		}
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	if pathguard.IsLink(gitInfo) {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	// Reject gitfiles immediately without opening .git or its target (ADR-005).
	if !gitInfo.IsDir() {
		return MissingGitMetadata(GitMissingWorktreeUnsupported), stats
	}

	inspect := func() (string, bool) { return e.inspectGitDir(gitEntryPath) }
	beforeStamp, ok := inspect()
	if !ok {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	return e.fetchGitMetadata(ctx, projectDir, beforeStamp, previous, inspect, &stats), stats
}

// fetchGitMetadata reuses previous on an unchanged stamp, otherwise runs the two fixed queries in dir.
func (e *LocalGitExtractor) fetchGitMetadata(
	ctx context.Context,
	dir, beforeStamp string,
	previous *GitMetadata,
	inspect func() (string, bool),
	stats *GitExtractStats,
) GitMetadata {
	if previous != nil && previous.MissingReason == nil && previous.Stamp != nil && *previous.Stamp == beforeStamp {
		return CloneGitMetadata(*previous)
	}

	exePath, err := e.gitExeResolver()
	if err != nil || exePath == "" {
		return MissingGitMetadata(GitMissingUnavailable)
	}
	env := BuildGitEnv(e.lookupEnv)

	stats.Invocations++
	branch, ok := e.readGitBranch(ctx, exePath, dir, env)
	if !ok {
		return MissingGitMetadata(GitMissingUnavailable)
	}
	stats.Invocations++
	commitAt, subject, ok := e.readGitLog(ctx, exePath, dir, env)
	if !ok {
		return MissingGitMetadata(GitMissingUnavailable)
	}

	afterStamp, ok := inspect()
	if !ok {
		return MissingGitMetadata(GitMissingUnavailable)
	}
	var finalStamp *string
	if afterStamp == beforeStamp {
		s := beforeStamp
		finalStamp = &s
	}
	return GitMetadata{
		Branch:        branch,
		LastCommitAt:  &commitAt,
		LastCommitMsg: &subject,
		MissingReason: nil,
		Stamp:         finalStamp,
	}
}

// ExtractWorktreeGitWithStats runs Git in a bare layout worktree only when ADR-012 holds.
func (e *LocalGitExtractor) ExtractWorktreeGitWithStats(
	ctx context.Context,
	root Root,
	worktree DiscoveredWorktree,
	previous *GitMetadata,
) (GitMetadata, GitExtractStats) {
	var stats GitExtractStats
	if root.Environment == EnvironmentWSL2 {
		return MissingGitMetadata(GitMissingWSL), stats
	}
	if ctx.Err() != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	parsedRoot, err := pathguard.ParsePath(root.Path)
	if err != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	resolvedRoot, err := e.fs.ResolveRoot(parsedRoot)
	if err != nil {
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	worktreeDir, err := resolvedRoot.Resolve(worktree.RelPath)
	if err != nil {
		return MissingGitMetadata(GitMissingWorktreeUnsupported), stats
	}
	wtInfo, err := e.fs.Lstat(worktreeDir)
	if err != nil || pathguard.IsLink(wtInfo) || !wtInfo.IsDir() {
		return MissingGitMetadata(GitMissingWorktreeUnsupported), stats
	}

	var unsafe bool
	inspect := func() (string, bool) {
		facts, ok := e.collectWorktreeGitFacts(resolvedRoot, worktree)
		if !ok || !IsWorktreeGitSafe(root, facts) {
			unsafe = true
			return "", false
		}
		return e.worktreeGitStamp(resolvedRoot, worktree)
	}
	beforeStamp, ok := inspect()
	if !ok {
		if unsafe {
			return MissingGitMetadata(GitMissingWorktreeUnsupported), stats
		}
		return MissingGitMetadata(GitMissingUnavailable), stats
	}
	return e.fetchGitMetadata(ctx, worktreeDir, beforeStamp, previous, inspect, &stats), stats
}

// collectWorktreeGitFacts reads the ADR-012 files; ok is false when a read fails for reasons other than absence.
func (e *LocalGitExtractor) collectWorktreeGitFacts(resolvedRoot pathguard.ResolvedRoot, wt DiscoveredWorktree) (WorktreeGitFacts, bool) {
	facts := WorktreeGitFacts{
		WorktreeRelPath: wt.RelPath,
		GitDirRelPath:   wt.GitDirRelPath,
		BareRelPath:     wt.BareRelPath,
	}
	if wt.RelPath == "" || wt.GitDirRelPath == "" || wt.BareRelPath == "" {
		return facts, false
	}
	for _, dirRel := range []string{wt.BareRelPath, wt.GitDirRelPath} {
		state := e.statWorktreeGitDir(resolvedRoot, dirRel)
		if state == worktreeEntryLink {
			facts.HasLink = true
			return facts, true
		}
		if state != worktreeEntryOK {
			return facts, false
		}
	}

	type fileSpec struct {
		rel      string
		limit    int64
		required bool
		data     *[]byte
		present  *bool
	}
	var gitFilePresent, backRefPresent, commonDirPresent bool
	specs := []fileSpec{
		{joinRelPath(wt.RelPath, gitEntryName), MaxWorktreeGitFileBytes, true, &facts.GitFile, &gitFilePresent},
		{joinRelPath(wt.GitDirRelPath, "gitdir"), MaxWorktreeGitPathFileBytes, true, &facts.BackRef, &backRefPresent},
		{joinRelPath(wt.GitDirRelPath, "commondir"), MaxWorktreeGitPathFileBytes, true, &facts.CommonDir, &commonDirPresent},
		{joinRelPath(wt.BareRelPath, "config"), MaxGitConfigBytes, false, &facts.BareConfig, &facts.BareConfigPresent},
		{joinRelPath(wt.GitDirRelPath, "config.worktree"), MaxGitConfigBytes, false, &facts.WorktreeConfig, &facts.WorktreeConfigPresent},
	}
	for _, spec := range specs {
		data, state := e.readWorktreeGitFile(resolvedRoot, spec.rel, spec.limit)
		switch state {
		case worktreeEntryLink:
			facts.HasLink = true
			return facts, true
		case worktreeEntryAbsent:
			if spec.required {
				return facts, false
			}
		case worktreeEntryOK:
			*spec.data = data
			*spec.present = true
		default:
			return facts, false
		}
	}

	forbidden := []string{
		joinRelPath(wt.BareRelPath, "objects/info/alternates"),
		joinRelPath(wt.BareRelPath, "objects/info/http-alternates"),
		joinRelPath(wt.BareRelPath, "commondir"),
		joinRelPath(wt.GitDirRelPath, "objects/info/alternates"),
		joinRelPath(wt.GitDirRelPath, "objects/info/http-alternates"),
	}
	for _, rel := range forbidden {
		target, err := resolvedRoot.Resolve(rel)
		if err != nil {
			facts.HasAlternates = true
			return facts, true
		}
		if _, err := e.fs.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			facts.HasAlternates = true
			return facts, true
		}
	}
	return facts, true
}

type worktreeEntryState int

const (
	worktreeEntryOK worktreeEntryState = iota
	worktreeEntryAbsent
	worktreeEntryLink
	worktreeEntryInvalid
)

func (e *LocalGitExtractor) statWorktreeGitDir(resolvedRoot pathguard.ResolvedRoot, rel string) worktreeEntryState {
	target, err := resolvedRoot.Resolve(rel)
	if err != nil {
		if errors.Is(err, pathguard.ErrLink) {
			return worktreeEntryLink
		}
		return worktreeEntryInvalid
	}
	info, err := e.fs.Lstat(target)
	switch {
	case err != nil:
		return worktreeEntryInvalid
	case pathguard.IsLink(info):
		return worktreeEntryLink
	case !info.IsDir():
		return worktreeEntryInvalid
	}
	return worktreeEntryOK
}

func (e *LocalGitExtractor) readWorktreeGitFile(resolvedRoot pathguard.ResolvedRoot, rel string, limit int64) ([]byte, worktreeEntryState) {
	target, err := resolvedRoot.Resolve(rel)
	if err != nil {
		if errors.Is(err, pathguard.ErrLink) {
			return nil, worktreeEntryLink
		}
		return nil, worktreeEntryInvalid
	}
	info, err := e.fs.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, worktreeEntryAbsent
		}
		return nil, worktreeEntryInvalid
	}
	if pathguard.IsLink(info) {
		return nil, worktreeEntryLink
	}
	if info.IsDir() || info.Size() > limit {
		return nil, worktreeEntryInvalid
	}
	data, err := e.fs.ReadFileBounded(target, limit)
	if err != nil {
		return nil, worktreeEntryInvalid
	}
	if data == nil {
		data = []byte{}
	}
	return data, worktreeEntryOK
}

// worktreeGitStamp stats `<gitdir>/HEAD`, its loose ref in `.bare`, `.bare/packed-refs` and `<gitdir>/logs/HEAD`.
func (e *LocalGitExtractor) worktreeGitStamp(resolvedRoot pathguard.ResolvedRoot, wt DiscoveredWorktree) (string, bool) {
	headPath, err := resolvedRoot.Resolve(joinRelPath(wt.GitDirRelPath, gitHeadFileName))
	if err != nil {
		return "", false
	}
	headInfo, err := e.fs.Lstat(headPath)
	if err != nil || pathguard.IsLink(headInfo) || headInfo.IsDir() || headInfo.Size() > MaxGitHeadBytes {
		return "", false
	}
	headBytes, err := e.fs.ReadFileBounded(headPath, MaxGitHeadBytes)
	if err != nil {
		return "", false
	}
	headContent := string(headBytes)
	refPath, isSymbolic, ok := ParseGitHeadRef(headContent)
	if !ok {
		return "", false
	}
	entries := []GitStampEntry{{
		Name:    gitHeadFileName,
		Exists:  true,
		MtimeNS: headInfo.ModTime().UnixNano(),
		Size:    headInfo.Size(),
	}}
	optional := []struct{ base, rel string }{
		{wt.BareRelPath, "packed-refs"},
		{wt.GitDirRelPath, "logs/HEAD"},
	}
	if isSymbolic {
		optional = append([]struct{ base, rel string }{{wt.BareRelPath, refPath}}, optional...)
	}
	for _, opt := range optional {
		entry, ok := e.statOptionalGitFile(resolvedRoot, joinRelPath(opt.base, opt.rel))
		if !ok {
			return "", false
		}
		entry.Name = opt.rel
		entries = append(entries, entry)
	}
	return FormatGitStamp(headContent, entries), true
}

func (e *LocalGitExtractor) readGitBranch(
	ctx context.Context,
	exePath, projectDir string,
	env []string,
) (*string, bool) {
	args := append(append([]string(nil), gitFixedArgs...), "symbolic-ref", "--quiet", "--short", "HEAD")
	res := e.runner.Run(ctx, GitCommandSpec{
		ExePath:        exePath,
		Dir:            projectDir,
		Args:           args,
		Env:            env,
		Timeout:        e.timeout,
		MaxOutputBytes: MaxGitOutputBytes,
	})
	if res.TimedOut || res.Err != nil {
		return nil, false
	}
	if res.ExitCode == 1 {
		return nil, true
	}
	if res.ExitCode != 0 {
		return nil, false
	}
	branch := strings.TrimRight(string(res.Stdout), "\r\n")
	if branch == "" {
		return nil, true
	}
	return &branch, true
}

func (e *LocalGitExtractor) readGitLog(
	ctx context.Context,
	exePath, projectDir string,
	env []string,
) (string, string, bool) {
	args := append(append([]string(nil), gitFixedArgs...),
		"log", "-1", "--no-show-signature", "--format=%cI%x00%s", "HEAD", "--",
	)
	res := e.runner.Run(ctx, GitCommandSpec{
		ExePath:        exePath,
		Dir:            projectDir,
		Args:           args,
		Env:            env,
		Timeout:        e.timeout,
		MaxOutputBytes: MaxGitOutputBytes,
	})
	if res.TimedOut || res.Err != nil || res.ExitCode != 0 {
		return "", "", false
	}
	return ParseGitLogOutput(res.Stdout)
}

func (e *LocalGitExtractor) inspectGitDir(gitDirPath string) (string, bool) {
	parsedGitDir, err := pathguard.ParsePath(gitDirPath)
	if err != nil {
		return "", false
	}
	resolvedGitDir, err := e.fs.ResolveRoot(parsedGitDir)
	if err != nil || !strings.EqualFold(resolvedGitDir.Path(), parsedGitDir.Path) {
		return "", false
	}

	for _, forbidden := range []string{"objects/info/alternates", "objects/info/http-alternates", "commondir"} {
		target, err := resolvedGitDir.Resolve(forbidden)
		if err != nil {
			return "", false
		}
		if _, err := e.fs.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			return "", false
		}
	}

	cfgPath, err := resolvedGitDir.Resolve("config")
	if err != nil {
		return "", false
	}
	if cfgInfo, err := e.fs.Lstat(cfgPath); err == nil {
		if pathguard.IsLink(cfgInfo) || cfgInfo.IsDir() || cfgInfo.Size() > MaxGitConfigBytes {
			return "", false
		}
		cfgBytes, err := e.fs.ReadFileBounded(cfgPath, MaxGitConfigBytes)
		if err != nil || !IsGitConfigSafe(cfgBytes) {
			return "", false
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}

	headPath, err := resolvedGitDir.Resolve("HEAD")
	if err != nil {
		return "", false
	}
	headInfo, err := e.fs.Lstat(headPath)
	if err != nil || pathguard.IsLink(headInfo) || headInfo.IsDir() || headInfo.Size() > MaxGitHeadBytes {
		return "", false
	}
	headBytes, err := e.fs.ReadFileBounded(headPath, MaxGitHeadBytes)
	if err != nil {
		return "", false
	}
	headContent := string(headBytes)
	refPath, isSymbolic, ok := ParseGitHeadRef(headContent)
	if !ok {
		return "", false
	}

	entries := []GitStampEntry{{
		Name:    "HEAD",
		Exists:  true,
		MtimeNS: headInfo.ModTime().UnixNano(),
		Size:    headInfo.Size(),
	}}
	if isSymbolic {
		entry, ok := e.statOptionalGitFile(resolvedGitDir, refPath)
		if !ok {
			return "", false
		}
		entries = append(entries, entry)
	}
	for _, optName := range []string{"packed-refs", "logs/HEAD"} {
		entry, ok := e.statOptionalGitFile(resolvedGitDir, optName)
		if !ok {
			return "", false
		}
		entries = append(entries, entry)
	}
	return FormatGitStamp(headContent, entries), true
}

func (e *LocalGitExtractor) statOptionalGitFile(resolvedGitDir pathguard.ResolvedRoot, rel string) (GitStampEntry, bool) {
	target, err := resolvedGitDir.Resolve(rel)
	if err != nil {
		return GitStampEntry{}, false
	}
	info, err := e.fs.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return GitStampEntry{Name: rel, Exists: false}, true
		}
		return GitStampEntry{}, false
	}
	if pathguard.IsLink(info) || info.IsDir() {
		return GitStampEntry{}, false
	}
	return GitStampEntry{
		Name:    rel,
		Exists:  true,
		MtimeNS: info.ModTime().UnixNano(),
		Size:    info.Size(),
	}, true
}

// SQLiteIndexStore persists root, project, document, task, and FTS state in SQLite.
type SQLiteIndexStore struct {
	db *db.DB
}

// NewSQLiteIndexStore constructs an IndexStore backed by database.
func NewSQLiteIndexStore(database *db.DB) *SQLiteIndexStore {
	return &SQLiteIndexStore{db: database}
}

// LoadRootSnapshot loads the indexed root, projects, and documents for root.Key.
func (s *SQLiteIndexStore) LoadRootSnapshot(ctx context.Context, root Root) (StoredRootSnapshot, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return StoredRootSnapshot{}, sql.ErrConnDone
	}
	sqlDB := s.db.SQL()

	var (
		rootID      int64
		displayPath string
		envStr      string
		stateStr    string
	)
	err := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, display_path, environment, scan_state FROM roots WHERE path_key = ?`,
		root.Key,
	).Scan(&rootID, &displayPath, &envStr, &stateStr)
	if errors.Is(err, sql.ErrNoRows) {
		return StoredRootSnapshot{Exists: false, Root: root}, nil
	}
	if err != nil {
		return StoredRootSnapshot{}, err
	}

	snapshot := StoredRootSnapshot{
		Exists: true,
		ID:     rootID,
		Root: Root{
			Path:        displayPath,
			Environment: Environment(envStr),
			Key:         root.Key,
		},
		State: ScanState(stateStr),
	}

	projRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, path_key, root_path, name, summary, tech_stack, preset, origin_url, indexed_at
		 FROM projects WHERE root_id = ? ORDER BY path_key`,
		rootID,
	)
	if err != nil {
		return StoredRootSnapshot{}, err
	}
	defer func() { _ = projRows.Close() }()

	projIdxByID := make(map[string]int)
	for projRows.Next() {
		var (
			p         StoredProject
			techJSON  string
			originURL sql.NullString
		)
		if err := projRows.Scan(&p.ID, &p.PathKey, &p.RootPath, &p.Name, &p.Summary, &techJSON, &p.Preset, &originURL, &p.IndexedAt); err != nil {
			return StoredRootSnapshot{}, err
		}
		p.OriginURL = nullStringPtr(originURL)
		if techJSON != "" && techJSON != "null" {
			if err := json.Unmarshal([]byte(techJSON), &p.TechStack); err != nil {
				return StoredRootSnapshot{}, err
			}
		}
		projIdxByID[p.ID] = len(snapshot.Projects)
		snapshot.Projects = append(snapshot.Projects, p)
	}
	if err := projRows.Err(); err != nil {
		return StoredRootSnapshot{}, err
	}

	wtRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT w.id, w.project_id, w.name, w.path_key, w.root_path, w.head_branch, w.is_representative,
		        w.git_branch, w.last_commit_at, w.last_commit_msg, w.git_missing_reason, w.git_stamp,
		        w.phases_total, w.phases_completed, w.phases_stamp
		 FROM worktrees w
		 JOIN projects p ON p.id = w.project_id
		 WHERE p.root_id = ?
		 ORDER BY w.project_id, w.name`,
		rootID,
	)
	if err != nil {
		return StoredRootSnapshot{}, err
	}
	defer func() { _ = wtRows.Close() }()

	type wtPos struct{ proj, wt int }
	wtPosByID := make(map[int64]wtPos)
	for wtRows.Next() {
		var (
			wt            StoredWorktree
			projectID     string
			headBranch    sql.NullString
			isRep         int
			branch        sql.NullString
			lastCommitAt  sql.NullString
			lastCommitMsg sql.NullString
			missingReason sql.NullString
			gitStamp      sql.NullString
			phasesTotal   sql.NullInt64
			phasesDone    sql.NullInt64
			phasesStamp   sql.NullString
		)
		if err := wtRows.Scan(
			&wt.ID, &projectID, &wt.Name, &wt.PathKey, &wt.RootPath, &headBranch, &isRep,
			&branch, &lastCommitAt, &lastCommitMsg, &missingReason, &gitStamp,
			&phasesTotal, &phasesDone, &phasesStamp,
		); err != nil {
			return StoredRootSnapshot{}, err
		}
		wt.HeadBranch = nullStringPtr(headBranch)
		wt.IsRepresentative = isRep != 0
		wt.Git = GitMetadata{
			Branch:        nullStringPtr(branch),
			LastCommitAt:  nullStringPtr(lastCommitAt),
			LastCommitMsg: nullStringPtr(lastCommitMsg),
			MissingReason: nullMissingReasonPtr(missingReason),
			Stamp:         nullStringPtr(gitStamp),
		}
		wt.Phases = StoredPhases{
			Total:     nullIntPtr(phasesTotal),
			Completed: nullIntPtr(phasesDone),
			Stamp:     nullStringPtr(phasesStamp),
		}
		idx, ok := projIdxByID[projectID]
		if !ok {
			continue
		}
		wtPosByID[wt.ID] = wtPos{proj: idx, wt: len(snapshot.Projects[idx].Worktrees)}
		snapshot.Projects[idx].Worktrees = append(snapshot.Projects[idx].Worktrees, wt)
	}
	if err := wtRows.Err(); err != nil {
		return StoredRootSnapshot{}, err
	}

	docRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT d.id, d.project_id, d.worktree_id, d.relative_path, d.mtime_ns, d.size, d.revision, d.body,
		        CASE WHEN pu.document_id IS NOT NULL THEN 1 ELSE 0 END
		 FROM documents d
		 JOIN projects p ON p.id = d.project_id
		 LEFT JOIN pending_updates pu ON pu.document_id = d.id
		 WHERE p.root_id = ?
		 ORDER BY d.worktree_id, d.relative_path`,
		rootID,
	)
	if err != nil {
		return StoredRootSnapshot{}, err
	}
	defer func() { _ = docRows.Close() }()

	for docRows.Next() {
		var (
			doc        StoredDocument
			worktreeID int64
			pending    int
		)
		if err := docRows.Scan(
			&doc.ID, &doc.ProjectID, &worktreeID, &doc.RelativePath, &doc.MtimeNS,
			&doc.Size, &doc.Revision, &doc.Body, &pending,
		); err != nil {
			return StoredRootSnapshot{}, err
		}
		doc.PendingUpdate = pending != 0
		if pos, ok := wtPosByID[worktreeID]; ok {
			wts := snapshot.Projects[pos.proj].Worktrees
			wts[pos.wt].Documents = append(wts[pos.wt].Documents, doc)
		}
	}
	if err := docRows.Err(); err != nil {
		return StoredRootSnapshot{}, err
	}

	return snapshot, nil
}

// CommitRoot persists root state, project changes, documents, tasks, and FTS in one transaction.
func (s *SQLiteIndexStore) CommitRoot(ctx context.Context, commit RootCommit) error {
	if s == nil || s.db == nil {
		return sql.ErrConnDone
	}
	return s.db.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO roots (path_key, display_path, environment, scan_state)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT(path_key) DO UPDATE SET
			   display_path = excluded.display_path,
			   environment = excluded.environment,
			   scan_state = excluded.scan_state`,
			commit.Root.Key, commit.Root.Path, string(commit.Root.Environment), string(commit.State),
		); err != nil {
			return err
		}
		var rootID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM roots WHERE path_key = ?`, commit.Root.Key).Scan(&rootID); err != nil {
			return err
		}
		if !commit.Reached {
			return nil
		}

		for _, delProjID := range commit.DeleteProjectIDs {
			if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id = ? AND root_id = ?`, delProjID, rootID); err != nil {
				return err
			}
		}

		for _, proj := range commit.UpsertProjects {
			if err := upsertProjectTx(ctx, tx, rootID, proj); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertProjectTx(ctx context.Context, tx *sql.Tx, rootID int64, proj ProjectCommit) error {
	var existingPathKey string
	err := tx.QueryRowContext(ctx, `SELECT path_key FROM projects WHERE id = ?`, proj.ID).Scan(&existingPathKey)
	if err == nil && existingPathKey != proj.PathKey {
		return fmt.Errorf("%w: %q vs %q", ErrProjectIDCollision, existingPathKey, proj.PathKey)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	techJSON := "[]"
	if len(proj.TechStack) > 0 {
		raw, err := json.Marshal(proj.TechStack)
		if err != nil {
			return err
		}
		techJSON = string(raw)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO projects (id, root_id, path_key, root_path, name, summary, tech_stack, preset, origin_url, indexed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   root_id = excluded.root_id,
		   path_key = excluded.path_key,
		   root_path = excluded.root_path,
		   name = excluded.name,
		   summary = excluded.summary,
		   tech_stack = excluded.tech_stack,
		   preset = excluded.preset,
		   origin_url = excluded.origin_url,
		   indexed_at = excluded.indexed_at`,
		proj.ID, rootID, proj.PathKey, proj.RootPath, proj.Name, proj.Summary, techJSON, proj.Preset, strPtrToNull(proj.OriginURL), proj.IndexedAt,
	); err != nil {
		return err
	}

	for _, delID := range proj.DeleteWorktreeIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM worktrees WHERE id = ? AND project_id = ?`, delID, proj.ID); err != nil {
			return err
		}
	}
	if len(proj.Worktrees) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worktrees SET is_representative = 0 WHERE project_id = ?`, proj.ID); err != nil {
		return err
	}
	for _, wt := range proj.Worktrees {
		if err := upsertWorktreeTx(ctx, tx, proj.ID, wt); err != nil {
			return err
		}
	}
	return nil
}

func upsertWorktreeTx(ctx context.Context, tx *sql.Tx, projectID string, wt WorktreeCommit) error {
	isRep := 0
	if wt.IsRepresentative {
		isRep = 1
	}
	args := []any{
		wt.Name, wt.PathKey, wt.RootPath, strPtrToNull(wt.HeadBranch), isRep,
		strPtrToNull(wt.Git.Branch),
		strPtrToNull(wt.Git.LastCommitAt),
		strPtrToNull(wt.Git.LastCommitMsg),
		reasonPtrToNull(wt.Git.MissingReason),
		strPtrToNull(wt.Git.Stamp),
		intPtrToNull(wt.Phases.Total),
		intPtrToNull(wt.Phases.Completed),
		strPtrToNull(wt.Phases.Stamp),
	}
	var worktreeID int64
	if wt.ExistingID > 0 {
		res, err := tx.ExecContext(
			ctx,
			`UPDATE worktrees SET name = ?, path_key = ?, root_path = ?, head_branch = ?, is_representative = ?,
			   git_branch = ?, last_commit_at = ?, last_commit_msg = ?, git_missing_reason = ?, git_stamp = ?,
			   phases_total = ?, phases_completed = ?, phases_stamp = ?
			 WHERE id = ? AND project_id = ?`,
			append(args, wt.ExistingID, projectID)...,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected > 0 {
			worktreeID = wt.ExistingID
		}
	}
	if worktreeID == 0 {
		// A row left by another project for the same directory would break path_key uniqueness.
		if _, err := tx.ExecContext(
			ctx,
			`DELETE FROM worktrees WHERE path_key = ? AND NOT (project_id = ? AND name = ?)`,
			wt.PathKey, projectID, wt.Name,
		); err != nil {
			return err
		}
		if err := tx.QueryRowContext(
			ctx,
			`INSERT INTO worktrees (name, path_key, root_path, head_branch, is_representative,
			   git_branch, last_commit_at, last_commit_msg, git_missing_reason, git_stamp,
			   phases_total, phases_completed, phases_stamp, project_id)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(project_id, name) DO UPDATE SET
			   path_key = excluded.path_key,
			   root_path = excluded.root_path,
			   head_branch = excluded.head_branch,
			   is_representative = excluded.is_representative,
			   git_branch = excluded.git_branch,
			   last_commit_at = excluded.last_commit_at,
			   last_commit_msg = excluded.last_commit_msg,
			   git_missing_reason = excluded.git_missing_reason,
			   git_stamp = excluded.git_stamp,
			   phases_total = excluded.phases_total,
			   phases_completed = excluded.phases_completed,
			   phases_stamp = excluded.phases_stamp
			 RETURNING id`,
			append(args, projectID)...,
		).Scan(&worktreeID); err != nil {
			return err
		}
	}

	for _, delDocID := range wt.DeleteDocumentIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ? AND worktree_id = ?`, delDocID, worktreeID); err != nil {
			return err
		}
	}
	for _, doc := range wt.UpsertDocuments {
		if err := upsertDocumentTx(ctx, tx, projectID, worktreeID, doc); err != nil {
			return err
		}
	}
	return updateWorktreeImagesTx(ctx, tx, worktreeID, wt.IconRelPath, wt.BannerRelPath)
}

// updateWorktreeImagesTx records the icon and banner and drops images nothing refers to (spec 005).
func updateWorktreeImagesTx(ctx context.Context, tx *sql.Tx, worktreeID int64, iconRel, bannerRel string) error {
	var iconID, bannerID sql.NullInt64
	for _, item := range []struct {
		rel string
		out *sql.NullInt64
	}{{iconRel, &iconID}, {bannerRel, &bannerID}} {
		if item.rel == "" {
			continue
		}
		id, err := ensureImageTx(ctx, tx, worktreeID, item.rel)
		if err != nil {
			return err
		}
		*item.out = sql.NullInt64{Int64: id, Valid: true}
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE worktrees SET icon_image_id = ?, banner_image_id = ? WHERE id = ?`,
		iconID, bannerID, worktreeID,
	); err != nil {
		return err
	}
	_, err := tx.ExecContext(
		ctx,
		`DELETE FROM images
		 WHERE worktree_id = ?
		   AND id NOT IN (SELECT image_id FROM document_images)
		   AND id NOT IN (SELECT icon_image_id FROM worktrees WHERE icon_image_id IS NOT NULL)
		   AND id NOT IN (SELECT banner_image_id FROM worktrees WHERE banner_image_id IS NOT NULL)`,
		worktreeID,
	)
	return err
}

func ensureImageTx(ctx context.Context, tx *sql.Tx, worktreeID int64, relPath string) (int64, error) {
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO images (worktree_id, rel_path) VALUES (?, ?) ON CONFLICT(worktree_id, rel_path) DO NOTHING`,
		worktreeID, relPath,
	); err != nil {
		return 0, err
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM images WHERE worktree_id = ? AND rel_path = ?`, worktreeID, relPath).Scan(&id)
	return id, err
}

func upsertDocumentTx(ctx context.Context, tx *sql.Tx, projectID string, worktreeID int64, doc UpsertDocumentInput) error {
	headingsJSON := "[]"
	if len(doc.Headings) > 0 {
		raw, err := json.Marshal(doc.Headings)
		if err != nil {
			return err
		}
		headingsJSON = string(raw)
	}

	var docID int64
	if doc.ExistingID > 0 {
		res, err := tx.ExecContext(
			ctx,
			`UPDATE documents
			 SET relative_path = ?, mtime_ns = ?, size = ?, revision = ?, body = ?, headings_json = ?
			 WHERE id = ? AND worktree_id = ?`,
			doc.RelativePath, doc.MtimeNS, doc.Size, doc.Revision, doc.Body, headingsJSON, doc.ExistingID, worktreeID,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected > 0 {
			docID = doc.ExistingID
		}
	}
	if docID == 0 {
		err := tx.QueryRowContext(
			ctx,
			`SELECT id FROM documents WHERE worktree_id = ? AND relative_path = ?`,
			worktreeID, doc.RelativePath,
		).Scan(&docID)
		switch {
		case err == nil:
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE documents
				 SET mtime_ns = ?, size = ?, revision = ?, body = ?, headings_json = ?
				 WHERE id = ?`,
				doc.MtimeNS, doc.Size, doc.Revision, doc.Body, headingsJSON, docID,
			); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			res, err := tx.ExecContext(
				ctx,
				`INSERT INTO documents (project_id, worktree_id, relative_path, mtime_ns, size, revision, body, headings_json)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				projectID, worktreeID, doc.RelativePath, doc.MtimeNS, doc.Size, doc.Revision, doc.Body, headingsJSON,
			)
			if err != nil {
				return err
			}
			docID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		default:
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE document_id = ?`, docID); err != nil {
		return err
	}
	for _, task := range doc.Tasks {
		doneVal := 0
		if task.Done {
			doneVal = 1
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO tasks (document_id, marker_offset, label, done) VALUES (?, ?, ?, ?)`,
			docID, task.MarkerOffset, task.Label, doneVal,
		); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_images WHERE document_id = ?`, docID); err != nil {
		return err
	}
	for ord, rel := range doc.Images {
		imageID, err := ensureImageTx(ctx, tx, worktreeID, rel)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO document_images (document_id, image_id, ord) VALUES (?, ?, ?)`,
			docID, imageID, ord,
		); err != nil {
			return err
		}
	}
	if doc.ClearPending {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pending_updates WHERE document_id = ?`, docID); err != nil {
			return err
		}
	}
	return nil
}

// ListDocumentKeysForUnregisteredRoots returns keys for all documents under roots not in activeRootKeys.
func (s *SQLiteIndexStore) ListDocumentKeysForUnregisteredRoots(ctx context.Context, activeRootKeys []string) ([]DocumentKey, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, sql.ErrConnDone
	}
	query := `SELECT d.project_id, w.name, d.relative_path, r.environment
		FROM documents d
		JOIN worktrees w ON w.id = d.worktree_id
		JOIN projects p ON p.id = d.project_id
		JOIN roots r ON r.id = p.root_id`
	var args []any
	if len(activeRootKeys) > 0 {
		query += ` WHERE r.path_key NOT IN (` + sqlPlaceholders(len(activeRootKeys)) + `)`
		args = toAnyArgs(activeRootKeys)
	}
	query += ` ORDER BY d.project_id, w.name, d.relative_path`

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var keys []DocumentKey
	for rows.Next() {
		var (
			projectID string
			worktree  string
			relPath   string
			envStr    string
		)
		if err := rows.Scan(&projectID, &worktree, &relPath, &envStr); err != nil {
			return nil, err
		}
		keys = append(keys, NewWorktreeDocumentKey(projectID, worktree, relPath, Environment(envStr)))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return keys, nil
}

// DeleteUnregisteredRoots deletes indexed roots not present in activeRootKeys in one transaction.
func (s *SQLiteIndexStore) DeleteUnregisteredRoots(ctx context.Context, activeRootKeys []string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, sql.ErrConnDone
	}
	var deleted int64
	err := s.db.WithTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var (
			res sql.Result
			err error
		)
		if len(activeRootKeys) == 0 {
			res, err = tx.ExecContext(ctx, `DELETE FROM roots`)
		} else {
			query := `DELETE FROM roots WHERE path_key NOT IN (` + sqlPlaceholders(len(activeRootKeys)) + `)`
			res, err = tx.ExecContext(ctx, query, toAnyArgs(activeRootKeys)...)
		}
		if err != nil {
			return err
		}
		deleted, err = res.RowsAffected()
		return err
	})
	return deleted, err
}

func sqlPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func toAnyArgs(items []string) []any {
	args := make([]any, len(items))
	for i, item := range items {
		args[i] = item
	}
	return args
}

func nullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func nullIntPtr(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

func intPtrToNull(p *int) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*p), Valid: true}
}

func nullMissingReasonPtr(ns sql.NullString) *GitMissingReason {
	if !ns.Valid {
		return nil
	}
	v := GitMissingReason(ns.String)
	return &v
}

func strPtrToNull(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

func reasonPtrToNull(p *GitMissingReason) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(*p), Valid: true}
}

const (
	hayatePathEnv  = "TENKYU_HAYATE_PATH"
	hayateFileName = ".hayate.jsonc"
	hayateEnvWin   = "windows"
	hayateEnvWSL   = "wsl"
	wslUNCPrefix   = `\\wsl.localhost\`
	// MaxSettingsFileBytes bounds config.jsonc and .hayate.jsonc reads.
	MaxSettingsFileBytes int64 = 1 * 1024 * 1024
)

// DefaultHayatePath returns the hayate settings location under home.
// TENKYU_HAYATE_PATH overrides it for tests and isolated runs.
func DefaultHayatePath(home string) string {
	if path := os.Getenv(hayatePathEnv); path != "" {
		return path
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, hayateFileName)
}

type hayateEntry struct {
	Env    *string `json:"env"`
	Path   *string `json:"path"`
	Distro *string `json:"distro"`
}

// LoadHayateRoots reads path as hayate settings. A missing file yields zero roots.
func LoadHayateRoots(path, home string) HayateRoots {
	result := HayateRoots{Path: path, State: HayateStateMissing}
	if path == "" {
		return result
	}
	data, err := readFileLimited(path, MaxSettingsFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return result
	}
	if err != nil {
		result.State = HayateStateError
		result.Err = err
		return result
	}
	roots, excluded, err := ParseHayateRoots(data, home)
	if err != nil {
		result.State = HayateStateError
		result.Err = err
		return result
	}
	result.State = HayateStateLoaded
	result.Roots = roots
	result.Excluded = excluded
	return result
}

// ParseHayateRoots converts hayate JSONC roots. File-level errors are returned;
// invalid entries are reported per entry and skipped.
func ParseHayateRoots(data []byte, home string) ([]Root, []HayateExclusion, error) {
	value, err := hujson.Parse(bytes.TrimPrefix(data, utf8BOM))
	if err != nil {
		return nil, nil, err
	}
	value.Standardize()
	var file struct {
		Roots json.RawMessage `json:"roots"`
	}
	if err := json.Unmarshal(value.Pack(), &file); err != nil {
		return nil, nil, err
	}
	trimmed := bytes.TrimSpace(file.Roots)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil, nil
	}
	if trimmed[0] != '[' {
		return nil, nil, errors.New("hayate roots must be an array")
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawEntries); err != nil {
		return nil, nil, err
	}
	var (
		roots    []Root
		excluded []HayateExclusion
	)
	for index, raw := range rawEntries {
		root, reason, detail := convertHayateEntry(raw, home)
		if reason != "" {
			excluded = append(excluded, HayateExclusion{Number: index + 1, Reason: reason, Detail: detail})
			continue
		}
		roots = append(roots, root)
	}
	return roots, excluded, nil
}

func convertHayateEntry(raw json.RawMessage, home string) (Root, HayateExclusionReason, string) {
	var entry hayateEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Root{}, HayateExcludedInvalidEntry, err.Error()
	}
	if entry.Path == nil || *entry.Path == "" {
		return Root{}, HayateExcludedMissingPath, ""
	}
	env := ""
	if entry.Env != nil {
		env = *entry.Env
	}
	var converted string
	switch env {
	case hayateEnvWin:
		path := *entry.Path
		if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
			if home == "" {
				return Root{}, HayateExcludedNoHome, path
			}
			path = strings.TrimRight(home, `\/`) + `\` + path[1:]
		}
		converted = strings.ReplaceAll(path, "/", `\`)
	case hayateEnvWSL:
		if entry.Distro == nil || *entry.Distro == "" {
			return Root{}, HayateExcludedMissingDistro, ""
		}
		distro := *entry.Distro
		if strings.ContainsAny(distro, `\/`) || distro == "." || distro == ".." {
			return Root{}, HayateExcludedInvalidDistro, distro
		}
		if !strings.HasPrefix(*entry.Path, "/") {
			return Root{}, HayateExcludedWSLNotAbs, *entry.Path
		}
		converted = wslUNCPrefix + distro + strings.ReplaceAll(*entry.Path, "/", `\`)
	default:
		return Root{}, HayateExcludedUnknownEnv, env
	}
	root, err := parseRoot(converted)
	if err != nil {
		return Root{}, HayateExcludedInvalidPath, err.Error()
	}
	return root, "", ""
}

func readFileLimited(path string, limit int64) ([]byte, error) {
	data, truncated, err := readFileBounded(path, limit)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), limit)
	}
	return data, nil
}

// ReplaceFileFunc atomically replaces targetPath with tempPath.
type ReplaceFileFunc func(targetPath, tempPath string) error

// RootSettingsStoreOptions configures where root settings are read and saved.
type RootSettingsStoreOptions struct {
	ConfigPath string
	HayatePath string
	Home       string
	Replace    ReplaceFileFunc
}

// RootSettingsStore loads merged root settings and saves config.jsonc roots.
// Loads and saves are serialized so a scan never reads a half-saved config.
type RootSettingsStore struct {
	mu         sync.Mutex
	configPath string
	hayatePath string
	home       string
	replace    ReplaceFileFunc
}

// NewRootSettingsStore builds a store; Replace defaults to os.Rename (MoveFileEx with replace).
func NewRootSettingsStore(opts RootSettingsStoreOptions) *RootSettingsStore {
	replace := opts.Replace
	if replace == nil {
		replace = func(targetPath, tempPath string) error { return os.Rename(tempPath, targetPath) }
	}
	return &RootSettingsStore{
		configPath: opts.ConfigPath,
		hayatePath: opts.HayatePath,
		home:       opts.Home,
		replace:    replace,
	}
}

// Load reads config.jsonc and hayate settings and merges their roots.
func (s *RootSettingsStore) Load() RootSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, _ := s.loadLocked()
	return settings
}

// ConfigLoader returns the merged scan snapshot loader.
func (s *RootSettingsStore) ConfigLoader() ConfigLoader {
	return func() (Config, error) {
		return s.Load().ScanConfig()
	}
}

// AddRoot appends raw to config.jsonc roots when revision still matches.
func (s *RootSettingsStore) AddRoot(revision, raw string) (RootSettings, error) {
	return s.edit(revision, func(settings RootSettings) ([]string, error) {
		return PlanAddRoot(settings, raw, parseRoot)
	})
}

// RemoveRoot removes raw from config.jsonc roots when revision still matches.
func (s *RootSettingsStore) RemoveRoot(revision, raw string) (RootSettings, error) {
	return s.edit(revision, func(settings RootSettings) ([]string, error) {
		return PlanRemoveRoot(settings, raw, parseRoot)
	})
}

func (s *RootSettingsStore) edit(revision string, plan func(RootSettings) ([]string, error)) (RootSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, original := s.loadLocked()
	if settings.ConfigErr != nil {
		return settings, settings.ConfigErr
	}
	if err := CheckRevision(settings, revision); err != nil {
		return settings, err
	}
	roots, err := plan(settings)
	if err != nil {
		return settings, err
	}
	updated, err := ReplaceConfigRoots(original, roots)
	if err != nil {
		return settings, err
	}
	if err := s.saveLocked(original, updated); err != nil {
		return settings, err
	}
	next, _ := s.loadLocked()
	return next, nil
}

func (s *RootSettingsStore) loadLocked() (RootSettings, []byte) {
	hayate := LoadHayateRoots(s.hayatePath, s.home)
	data, err := readFileLimited(s.configPath, MaxSettingsFileBytes)
	if err != nil {
		settings := NewRootSettings(Config{}, err, hayate)
		settings.ConfigPath = s.configPath
		return settings, nil
	}
	revision := configRevision(data)
	// hujson's Standardize rewrites its input in place; keep data as the original bytes.
	config, rawRoots, err := parseConfigWithRaw(bytes.Clone(data))
	settings := NewRootSettings(config, err, hayate)
	settings.ConfigPath = s.configPath
	settings.Revision = revision
	settings.RawRoots = rawRoots
	return settings, data
}

func parseConfigWithRaw(data []byte) (Config, []string, error) {
	value, err := hujson.Parse(bytes.TrimPrefix(data, utf8BOM))
	if err != nil {
		return Config{}, nil, &ConfigError{Kind: ConfigErrorSyntax, Index: -1, OtherIndex: -1, Err: err}
	}
	value.Standardize()
	var file configFile
	if err := json.Unmarshal(value.Pack(), &file); err != nil {
		return Config{}, nil, &ConfigError{Kind: ConfigErrorSyntax, Index: -1, OtherIndex: -1, Err: err}
	}
	config, err := NewConfig(file.Version, file.Roots, parseRoot)
	if err != nil {
		return Config{}, nil, err
	}
	return config, file.Roots, nil
}

func configRevision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ReplaceConfigRoots rewrites only the roots value of a config.jsonc document,
// keeping every other byte. The result has no UTF-8 BOM.
func ReplaceConfigRoots(original []byte, roots []string) ([]byte, error) {
	body := bytes.TrimPrefix(original, utf8BOM)
	value, err := hujson.Parse(body)
	if err != nil {
		return nil, &ConfigError{Kind: ConfigErrorSyntax, Index: -1, OtherIndex: -1, Err: err}
	}
	if _, ok := value.Value.(*hujson.Object); !ok {
		return nil, &ConfigError{Kind: ConfigErrorSyntax, Index: -1, OtherIndex: -1, Err: errors.New("config must be an object")}
	}
	newline := "\n"
	if bytes.Contains(body, []byte("\r\n")) {
		newline = "\r\n"
	}
	var out bytes.Buffer
	if target := value.Find("/roots"); target != nil {
		start, end := target.StartOffset, target.EndOffset
		multiline := bytes.ContainsAny(body[start:end], "\n")
		array, err := formatRootsArray(roots, multiline, newline, lineIndent(body, start))
		if err != nil {
			return nil, err
		}
		out.Grow(len(body) + len(array))
		out.Write(body[:start])
		out.WriteString(array)
		out.Write(body[end:])
		return out.Bytes(), nil
	}
	array, err := formatRootsArray(roots, false, newline, "")
	if err != nil {
		return nil, err
	}
	insertAt := value.StartOffset + 1
	member := `"roots":` + array
	if len(value.Value.(*hujson.Object).Members) > 0 {
		member += ","
	}
	out.Write(body[:insertAt])
	out.WriteString(member)
	out.Write(body[insertAt:])
	return out.Bytes(), nil
}

func formatRootsArray(roots []string, multiline bool, newline, indent string) (string, error) {
	if len(roots) == 0 {
		return "[]", nil
	}
	quoted := make([]string, len(roots))
	for i, root := range roots {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(root); err != nil {
			return "", err
		}
		quoted[i] = strings.TrimSuffix(buf.String(), "\n")
	}
	if !multiline {
		return "[" + strings.Join(quoted, ", ") + "]", nil
	}
	step := "  "
	if strings.Contains(indent, "\t") {
		step = "\t"
	}
	inner := newline + indent + step
	return "[" + inner + strings.Join(quoted, ","+inner) + newline + indent + "]", nil
}

func lineIndent(body []byte, offset int) string {
	lineStart := bytes.LastIndexByte(body[:offset], '\n') + 1
	end := lineStart
	for end < offset && (body[end] == ' ' || body[end] == '\t') {
		end++
	}
	return string(body[lineStart:end])
}

func (s *RootSettingsStore) saveLocked(original, updated []byte) (err error) {
	dir := filepath.Dir(s.configPath)
	temp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	replaced := false
	defer func() {
		if !replaced {
			_ = temp.Close()
			if removeErr := os.Remove(tempName); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) && err == nil {
				err = removeErr
			}
		}
	}()
	if err := copyProtectedDACL(s.configPath, tempName); err != nil {
		return err
	}
	if _, err := temp.Write(updated); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	current, err := readFileLimited(s.configPath, MaxSettingsFileBytes)
	if err != nil {
		return err
	}
	if configRevision(current) != configRevision(original) {
		return editError(RootEditConflict, RootEditReasonRevision, s.configPath, "", nil)
	}
	if err := s.replace(s.configPath, tempName); err != nil {
		return err
	}
	replaced = true
	return nil
}

// copyProtectedDACL applies the original's protected DACL to the temp file
// before any body bytes are written, so the new content is never more exposed.
func copyProtectedDACL(originalPath, tempPath string) error {
	sd, err := windows.GetNamedSecurityInfo(originalPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return nil
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(tempPath, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
