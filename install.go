package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type installedGo struct {
	Version    goVersion
	HasVersion bool
	Root       string
	Binary     string
}

func detectInstalledGo(ctx context.Context, gorootOverride string) (installedGo, error) {
	var result installedGo

	binary, err := exec.LookPath("go")
	if err == nil {
		result.Binary = binary
		output, err := runGo(ctx, binary, "version")
		if err != nil {
			return installedGo{}, err
		}
		v, err := parseGoVersionOutput(output)
		if err != nil {
			return installedGo{}, fmt.Errorf("parse installed Go version: %w", err)
		}
		result.Version = v
		result.HasVersion = true
	} else if !errors.Is(err, exec.ErrNotFound) {
		return installedGo{}, fmt.Errorf("find go command: %w", err)
	}

	root := gorootOverride
	if root == "" && result.Binary != "" {
		output, err := runGo(ctx, result.Binary, "env", "GOROOT")
		if err != nil {
			return installedGo{}, err
		}
		root = strings.TrimSpace(output)
	}
	if root == "" {
		root = defaultGoRoot()
	}
	if root == "" {
		return installedGo{}, fmt.Errorf("cannot determine the Go installation directory on %s", runtime.GOOS)
	}

	root, err = resolvePath(root)
	if err != nil {
		return installedGo{}, fmt.Errorf("resolve GOROOT %q: %w", root, err)
	}
	result.Root = root
	return result, nil
}

func runGo(ctx context.Context, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	output, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return "", fmt.Errorf("run %s %s: %w: %s", binary, strings.Join(args, " "), err, detail)
		}
		return "", fmt.Errorf("run %s %s: %w", binary, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(output)), nil
}

func defaultGoRoot() string {
	switch runtime.GOOS {
	case "linux", "darwin":
		return "/usr/local/go"
	default:
		return ""
	}
}

func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return resolvePathAbs(abs)
}

func resolvePathAbs(abs string) (string, error) {
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	parent := filepath.Dir(abs)
	if parent == abs {
		return abs, nil
	}
	resolvedParent, err := resolvePathAbs(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(abs)), nil
}

func installGo(ctx context.Context, client *http.Client, d distribution, root string, stdout io.Writer) (goVersion, error) {
	if root == "" || filepath.Dir(root) == root {
		return goVersion{}, fmt.Errorf("refusing to install into unsafe GOROOT %q", root)
	}

	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return goVersion{}, installWriteError(parent, err)
	}
	stageDir, err := os.MkdirTemp(parent, ".upgrade-go-*")
	if err != nil {
		return goVersion{}, installWriteError(parent, err)
	}
	defer os.RemoveAll(stageDir)

	fmt.Fprintf(stdout, "Downloading %s", d.URL)
	if d.Size > 0 {
		fmt.Fprintf(stdout, " (%s)", humanSize(d.Size))
	}
	fmt.Fprintln(stdout)

	archivePath := filepath.Join(stageDir, filepath.Base(d.Filename))
	if err := downloadArchive(ctx, client, d, archivePath); err != nil {
		return goVersion{}, err
	}
	fmt.Fprintln(stdout, "Checksum verified.")

	fmt.Fprintln(stdout, "Extracting archive...")
	if err := extractTarGz(archivePath, stageDir); err != nil {
		return goVersion{}, fmt.Errorf("extract Go archive: %w", err)
	}
	stagedRoot := filepath.Join(stageDir, "go")
	if _, err := os.Stat(filepath.Join(stagedRoot, "bin", "go")); err != nil {
		return goVersion{}, fmt.Errorf("downloaded archive does not contain go/bin/go: %w", err)
	}

	backupPath := filepath.Join(stageDir, "old-go")
	oldExists := false
	if _, err := os.Stat(root); err == nil {
		if err := os.Rename(root, backupPath); err != nil {
			return goVersion{}, fmt.Errorf("move existing Go installation out of the way: %w", err)
		}
		oldExists = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return goVersion{}, fmt.Errorf("inspect existing Go installation: %w", err)
	}

	if err := os.Rename(stagedRoot, root); err != nil {
		if oldExists {
			if restoreErr := os.Rename(backupPath, root); restoreErr != nil {
				return goVersion{}, fmt.Errorf("install new Go version: %w (restore previous installation: %v)", err, restoreErr)
			}
		}
		return goVersion{}, fmt.Errorf("install new Go version: %w", err)
	}

	newVersion, verifyErr := verifyInstall(ctx, root)
	if verifyErr != nil {
		rollbackErr := rollbackInstall(root, backupPath, stageDir, oldExists)
		if rollbackErr != nil {
			return goVersion{}, fmt.Errorf("verify new Go installation: %v (rollback also failed: %v)", verifyErr, rollbackErr)
		}
		return goVersion{}, fmt.Errorf("verify new Go installation: %w", verifyErr)
	}
	if newVersion.compare(d.Version) != 0 {
		rollbackErr := rollbackInstall(root, backupPath, stageDir, oldExists)
		if rollbackErr != nil {
			return goVersion{}, fmt.Errorf("installed Go reports %s, expected %s (rollback also failed: %v)", newVersion, d.Version, rollbackErr)
		}
		return goVersion{}, fmt.Errorf("installed Go reports %s, expected %s", newVersion, d.Version)
	}

	return newVersion, nil
}

func installWriteError(dir string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("cannot write to %s: %w (re-run with sufficient permissions, for example using sudo)", dir, err)
	}
	return fmt.Errorf("prepare installation in %s: %w", dir, err)
}

func verifyInstall(ctx context.Context, root string) (goVersion, error) {
	binary := filepath.Join(root, "bin", "go")
	output, err := runGo(ctx, binary, "version")
	if err != nil {
		return goVersion{}, err
	}
	v, err := parseGoVersionOutput(output)
	if err != nil {
		return goVersion{}, fmt.Errorf("parse new Go version: %w", err)
	}
	return v, nil
}

func rollbackInstall(root, backupPath, stageDir string, oldExists bool) error {
	failedPath := filepath.Join(stageDir, "failed-go")
	if err := os.Rename(root, failedPath); err != nil {
		return fmt.Errorf("move failed installation aside: %w", err)
	}
	if !oldExists {
		return nil
	}
	if err := os.Rename(backupPath, root); err != nil {
		return fmt.Errorf("restore previous installation: %w", err)
	}
	return nil
}

func extractTarGz(archivePath, dest string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var directoryModes []directoryMode

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}

		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." {
			continue
		}
		if name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) {
			return fmt.Errorf("archive contains unsafe path %q", hdr.Name)
		}
		if name != "go" && !strings.HasPrefix(name, "go/") {
			return fmt.Errorf("archive contains unexpected top-level path %q", hdr.Name)
		}

		target, err := secureJoin(dest, name)
		if err != nil {
			return err
		}
		mode := fs.FileMode(hdr.Mode).Perm()

		switch hdr.Typeflag {
		case tar.TypeDir:
			if mode == 0 {
				mode = 0o755
			}
			if err := os.MkdirAll(target, mode|0o700); err != nil {
				return err
			}
			directoryModes = append(directoryModes, directoryMode{path: target, mode: mode})

		case tar.TypeReg, tar.TypeRegA:
			if mode == 0 {
				mode = 0o644
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if err := os.Chmod(target, mode); err != nil {
				return err
			}

		case tar.TypeSymlink:
			if err := validateLinkTarget(dest, target, hdr.Linkname); err != nil {
				return fmt.Errorf("unsafe symlink %q: %w", hdr.Name, err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}

		case tar.TypeLink:
			linkName := path.Clean(hdr.Linkname)
			if linkName != "go" && !strings.HasPrefix(linkName, "go/") {
				return fmt.Errorf("unsafe hard link %q: target %q is outside go/", hdr.Name, hdr.Linkname)
			}
			linkTarget, err := secureJoin(dest, linkName)
			if err != nil {
				return fmt.Errorf("unsafe hard link %q: %w", hdr.Name, err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Link(linkTarget, target); err != nil {
				return err
			}

		default:
			return fmt.Errorf("archive contains unsupported entry %q (type %d)", hdr.Name, hdr.Typeflag)
		}
	}

	sort.Slice(directoryModes, func(i, j int) bool {
		return len(directoryModes[i].path) > len(directoryModes[j].path)
	})
	for _, dir := range directoryModes {
		if err := os.Chmod(dir.path, dir.mode); err != nil {
			return err
		}
	}
	return nil
}

type directoryMode struct {
	path string
	mode fs.FileMode
}

func secureJoin(root, name string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(name))
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes extraction directory", name)
	}
	return target, nil
}

func validateLinkTarget(root, linkPath, linkname string) error {
	if linkname == "" || path.IsAbs(linkname) {
		return fmt.Errorf("invalid target %q", linkname)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(linkname)))
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("target %q escapes extraction directory", linkname)
	}
	return nil
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
