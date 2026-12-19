// Command acceptance prepares fixed acceptance data, aggregates measurements, and verifies the distribution build.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
)

const usage = `usage:
  acceptance generate --root <empty dir> --seed <n>
  acceptance mutate   --root <dir> --round <n> [--commit]
  acceptance median   --input <measurements.csv>
  acceptance dist     [--out <empty dir>] [--keep]`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "generate":
		return runGenerate(args[1:], stdout)
	case "mutate":
		return runMutate(args[1:], stdout)
	case "median":
		return runMedian(args[1:], stdout)
	case "dist":
		return runDist(args[1:], stdout)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

func runGenerate(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	root := fs.String("root", "", "empty output root")
	seed := fs.Uint64("seed", 1, "dataset seed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *root == "" {
		return errors.New("--root is required")
	}
	git, err := newExecGit()
	if err != nil {
		return err
	}
	res, err := Generate(*root, *seed, git)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "projects=%d documents=%d commits=%d\n", res.Projects, res.Documents, res.Commits)
	return err
}

func runMutate(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("mutate", flag.ContinueOnError)
	root := fs.String("root", "", "generated dataset root")
	round := fs.Int("round", 0, "measurement round (1..)")
	commit := fs.Bool("commit", false, "add one commit to the changed project (M-SCAN condition B)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *root == "" {
		return errors.New("--root is required")
	}
	git, err := newExecGit()
	if err != nil {
		return err
	}
	res, err := Mutate(*root, *round, *commit, git)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "changed=%s size=%d->%d commit_added=%t\n", res.Path, res.SizeBefore, res.SizeAfter, res.CommitAdded)
	return err
}

func runMedian(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("median", flag.ContinueOnError)
	input := fs.String("input", "", "measurement CSV")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *input == "" {
		return errors.New("--input is required")
	}
	f, err := os.Open(*input)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	ms, err := ParseMeasurements(f)
	if err != nil {
		return err
	}
	summaries, err := Summarize(ms)
	if err != nil {
		return err
	}
	return WriteSummary(stdout, summaries)
}

func runDist(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("dist", flag.ContinueOnError)
	out := fs.String("out", "", "empty output directory (default: new temp dir)")
	keep := fs.Bool("keep", false, "keep the temp output directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repo, err := os.Getwd()
	if err != nil {
		return err
	}
	dir := *out
	if dir == "" {
		dir, err = os.MkdirTemp("", "tenkyu-dist-")
		if err != nil {
			return err
		}
		if !*keep {
			defer func() { _ = os.RemoveAll(dir) }()
		}
	}
	exe, err := BuildDist(repo, dir)
	if err != nil {
		return err
	}
	report, err := VerifyDist(repo, exe)
	if err != nil {
		return fmt.Errorf("T-ACCEPT-02: %w", err)
	}
	_, err = fmt.Fprintf(stdout, "T-ACCEPT-02 ok: exe=%s cgo=0 trimpath=true assets=%d binding_ids=%d\n",
		report.Exe, report.Assets, report.BindingIDs)
	return err
}

type execGit struct {
	path string
}

func newExecGit() (*execGit, error) {
	p, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git not found: %w", err)
	}
	return &execGit{path: p}, nil
}

// Run isolates git from user/system config so commits and line endings are identical across machines.
func (g *execGit) Run(dir string, env []string, args ...string) error {
	cmd := exec.Command(g.path, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=tenkyu-acceptance",
		"GIT_AUTHOR_EMAIL=acceptance@example.invalid",
		"GIT_COMMITTER_NAME=tenkyu-acceptance",
		"GIT_COMMITTER_EMAIL=acceptance@example.invalid",
	)
	cmd.Env = append(cmd.Env, env...)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %w\n%s", args, err, output)
	}
	return nil
}
