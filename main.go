package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var buildVersion = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "upgrade-go: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("upgrade-go", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		checkOnly bool
		yes       bool
		goroot    string
		showVer   bool
	)
	fs.BoolVar(&checkOnly, "check", false, "check for an update without installing it")
	fs.BoolVar(&yes, "yes", false, "install without asking for confirmation")
	fs.BoolVar(&yes, "y", false, "shorthand for -yes")
	fs.StringVar(&goroot, "goroot", "", "Go installation directory to upgrade (default: detected GOROOT)")
	fs.BoolVar(&showVer, "version", false, "print the upgrade-go version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: upgrade-go [flags]

Checks the installed Go version, finds the latest stable release, and installs
the official Go archive from https://go.dev/dl/.

Flags:
`)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if showVer {
		fmt.Fprintf(stdout, "upgrade-go %s (%s/%s)\n", buildVersion, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return fmt.Errorf("automatic installation is supported on Linux and macOS only (this is %s/%s)", runtime.GOOS, runtime.GOARCH)
	}

	current, err := detectInstalledGo(ctx, goroot)
	if err != nil {
		return err
	}
	if current.HasVersion {
		fmt.Fprintf(stdout, "Current: %s (%s)\n", current.Version, current.Root)
	} else {
		fmt.Fprintf(stdout, "Current: not installed (%s)\n", current.Root)
	}

	client := &http.Client{Timeout: 30 * time.Minute}
	latest, err := latestDistribution(ctx, client, defaultReleasesURL, defaultDownloadBase, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Latest:  %s\n", latest.Version)

	if current.HasVersion {
		switch current.Version.compare(latest.Version) {
		case 0:
			fmt.Fprintf(stdout, "Go is up to date (%s).\n", current.Version)
			return nil
		case 1:
			fmt.Fprintf(stdout, "Installed Go (%s) is newer than the latest stable release (%s); nothing to do.\n", current.Version, latest.Version)
			return nil
		}
		fmt.Fprintf(stdout, "Update available: %s -> %s\n", current.Version, latest.Version)
	} else {
		fmt.Fprintf(stdout, "Go %s will be installed.\n", latest.Version)
	}

	if checkOnly {
		return nil
	}
	if !yes {
		if !isTerminal(stdin) {
			return fmt.Errorf("confirmation is required; re-run with -y to install non-interactively")
		}
		ok, err := confirm(stdin, stderr, fmt.Sprintf("Install Go %s in %s?", latest.Version, current.Root))
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(stdout, "Upgrade cancelled.")
			return nil
		}
	}

	newVersion, err := installGo(ctx, client, latest, current.Root, stdout)
	if err != nil {
		return err
	}

	if current.HasVersion {
		fmt.Fprintf(stdout, "Successfully upgraded Go from %s to %s in %s.\n", current.Version, newVersion, current.Root)
	} else {
		fmt.Fprintf(stdout, "Successfully installed Go %s in %s.\n", newVersion, current.Root)
	}
	warnIfDifferentGoOnPath(stderr, current.Binary, filepath.Join(current.Root, "bin", "go"))
	return nil
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func confirm(stdin io.Reader, stderr io.Writer, question string) (bool, error) {
	fmt.Fprintf(stderr, "%s [y/N] ", question)
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

func warnIfDifferentGoOnPath(stderr io.Writer, pathGo, installedGo string) {
	if pathGo == "" {
		fmt.Fprintf(stderr, "Note: `go` was not found on PATH. Add %s to PATH.\n", filepath.Dir(installedGo))
		return
	}
	pathGo, err1 := filepath.EvalSymlinks(pathGo)
	installedGo, err2 := filepath.EvalSymlinks(installedGo)
	if err1 == nil && err2 == nil && pathGo == installedGo {
		return
	}
	fmt.Fprintf(stderr, "Note: `go` on PATH resolves to %s, not %s. You may need to update PATH or your shell hash.\n", pathGo, installedGo)
}
