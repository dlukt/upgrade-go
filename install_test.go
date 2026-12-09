package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testTarEntry struct {
	name     string
	typeflag byte
	mode     int64
	body     string
	linkname string
}

func writeTestTarGz(t *testing.T, filename string, entries []testTarEntry) {
	t.Helper()

	f, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     entry.name,
			Mode:     entry.mode,
			Typeflag: typeflag,
			Linkname: entry.linkname,
		}
		if typeflag == tar.TypeReg {
			hdr.Size = int64(len(entry.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typeflag == tar.TypeReg {
			if _, err := io.WriteString(tw, entry.body); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractTarGz(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "go.tar.gz")
	writeTestTarGz(t, archive, []testTarEntry{
		{name: "go", typeflag: tar.TypeDir, mode: 0o755},
		{name: "go/bin", typeflag: tar.TypeDir, mode: 0o755},
		{name: "go/bin/go", mode: 0o755, body: "fake go"},
		{name: "go/README", mode: 0o644, body: "read me"},
		{name: "go/bin/go-link", typeflag: tar.TypeSymlink, linkname: "go"},
		{name: "go/bin/go-hard", typeflag: tar.TypeLink, linkname: "go/bin/go"},
	})

	dest := t.TempDir()
	if err := extractTarGz(archive, dest); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(filepath.Join(dest, "go", "bin", "go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "fake go" {
		t.Errorf("go content = %q", content)
	}
	info, err := os.Stat(filepath.Join(dest, "go", "bin", "go"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("go mode = %o, want 755", info.Mode().Perm())
	}
	link, err := os.Readlink(filepath.Join(dest, "go", "bin", "go-link"))
	if err != nil {
		t.Fatal(err)
	}
	if link != "go" {
		t.Errorf("symlink = %q", link)
	}
	hardlinkContent, err := os.ReadFile(filepath.Join(dest, "go", "bin", "go-hard"))
	if err != nil {
		t.Fatal(err)
	}
	if string(hardlinkContent) != "fake go" {
		t.Errorf("hard link content = %q", hardlinkContent)
	}
}

func TestExtractTarGzRejectsUnsafePaths(t *testing.T) {
	tests := []struct {
		name    string
		entries []testTarEntry
	}{
		{
			name: "parent traversal",
			entries: []testTarEntry{
				{name: "../outside", mode: 0o644, body: "bad"},
			},
		},
		{
			name: "unexpected top level",
			entries: []testTarEntry{
				{name: "other/file", mode: 0o644, body: "bad"},
			},
		},
		{
			name: "symlink escape",
			entries: []testTarEntry{
				{name: "go/escape", typeflag: tar.TypeSymlink, linkname: "../../outside"},
			},
		},
		{
			name: "hardlink escape",
			entries: []testTarEntry{
				{name: "go/hard", typeflag: tar.TypeLink, linkname: "../../outside"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "go.tar.gz")
			writeTestTarGz(t, archive, tt.entries)
			err := extractTarGz(archive, t.TempDir())
			if err == nil {
				t.Fatal("expected extraction to fail")
			}
		})
	}
}

func TestInstallGo(t *testing.T) {
	archive := makeInstallArchive(t, "#!/bin/sh\necho 'go version go1.27.5 linux/amd64'\n")
	dist, server := serveDistribution(t, archive, "go1.27.5")
	defer server.Close()

	root := filepath.Join(t.TempDir(), "go")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "old-install")
	if err := os.WriteFile(marker, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := installGo(context.Background(), server.Client(), dist, root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != "go1.27.5" {
		t.Errorf("installed version = %s", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("old installation still exists: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(root, "bin", "go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "go version go1.27.5") {
		t.Errorf("unexpected installed go: %q", content)
	}
	entries, err := os.ReadDir(filepath.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".upgrade-go-") {
			t.Errorf("temporary directory left behind: %s", entry.Name())
		}
	}
}

func TestInstallGoRollsBackOnVerificationFailure(t *testing.T) {
	archive := makeInstallArchive(t, "#!/bin/sh\necho 'broken install' >&2\nexit 1\n")
	dist, server := serveDistribution(t, archive, "go1.27.5")
	defer server.Close()

	root := filepath.Join(t.TempDir(), "go")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "old-install")
	if err := os.WriteFile(marker, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := installGo(context.Background(), server.Client(), dist, root, io.Discard); err == nil {
		t.Fatal("expected installation to fail")
	}
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("previous installation was not restored: %v", err)
	}
	if string(content) != "old" {
		t.Errorf("restored marker = %q", content)
	}
}

func makeInstallArchive(t *testing.T, goScript string) []byte {
	t.Helper()

	archive := filepath.Join(t.TempDir(), "go.tar.gz")
	writeTestTarGz(t, archive, []testTarEntry{
		{name: "go", typeflag: tar.TypeDir, mode: 0o755},
		{name: "go/bin", typeflag: tar.TypeDir, mode: 0o755},
		{name: "go/bin/go", mode: 0o755, body: goScript},
	})
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func serveDistribution(t *testing.T, archive []byte, version string) (distribution, *httptest.Server) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/go.tar.gz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
		w.Write(archive)
	}))
	sum := sha256.Sum256(archive)
	v, err := parseGoVersion(version)
	if err != nil {
		t.Fatal(err)
	}
	return distribution{
		Version:  v,
		Filename: "go.tar.gz",
		URL:      server.URL + "/go.tar.gz",
		SHA256:   fmt.Sprintf("%x", sum),
		Size:     int64(len(archive)),
	}, server
}

func TestHumanSize(t *testing.T) {
	if got := humanSize(1024); got != "1.0 KiB" {
		t.Errorf("humanSize(1024) = %q", got)
	}
	if got := humanSize(70 * 1024 * 1024); got != "70.0 MiB" {
		t.Errorf("humanSize(70MiB) = %q", got)
	}
}
