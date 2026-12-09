package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLatestDistribution(t *testing.T) {
	const metadata = `[
		{
			"version": "go1.27.4",
			"stable": true,
			"files": [
				{"filename": "go1.27.4.linux-amd64.tar.gz", "os": "linux", "arch": "amd64", "kind": "archive", "sha256": "old", "size": 10}
			]
		},
		{
			"version": "go1.27.5",
			"stable": true,
			"files": [
				{"filename": "go1.27.5.src.tar.gz", "os": "", "arch": "", "kind": "source", "sha256": "source"},
				{"filename": "go1.27.5.linux-amd64.tar.gz", "os": "linux", "arch": "amd64", "kind": "archive", "sha256": "abc123", "size": 42}
			]
		}
	]`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metadata" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, metadata)
	}))
	defer server.Close()

	got, err := latestDistribution(context.Background(), server.Client(), server.URL+"/metadata", server.URL+"/dl/", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version.String() != "go1.27.5" {
		t.Errorf("version = %s, want go1.27.5", got.Version)
	}
	if got.Filename != "go1.27.5.linux-amd64.tar.gz" {
		t.Errorf("filename = %q", got.Filename)
	}
	if got.URL != server.URL+"/dl/go1.27.5.linux-amd64.tar.gz" {
		t.Errorf("URL = %q", got.URL)
	}
	if got.SHA256 != "abc123" {
		t.Errorf("SHA256 = %q", got.SHA256)
	}
	if got.Size != 42 {
		t.Errorf("Size = %d", got.Size)
	}
}

func TestLatestDistributionMissingPlatform(t *testing.T) {
	const metadata = `[
		{"version": "go1.27.5", "stable": true, "files": [
			{"filename": "go1.27.5.linux-amd64.tar.gz", "os": "linux", "arch": "amd64", "kind": "archive", "sha256": "abc"}
		]}
	]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, metadata)
	}))
	defer server.Close()

	_, err := latestDistribution(context.Background(), server.Client(), server.URL, server.URL+"/dl/", "darwin", "arm64")
	if err == nil {
		t.Fatal("expected an error for an unsupported platform")
	}
}

func TestDownloadArchive(t *testing.T) {
	payload := []byte("pretend this is a Go archive")
	sum := sha256.Sum256(payload)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good":
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
			w.Write(payload)
		case "/bad-checksum":
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	goodPath := filepath.Join(dir, "good.tar.gz")
	err := downloadArchive(context.Background(), server.Client(), distribution{
		Filename: "go.tar.gz",
		URL:      server.URL + "/good",
		SHA256:   fmt.Sprintf("%x", sum),
		Size:     int64(len(payload)),
	}, goodPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(goodPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded content = %q", got)
	}

	badPath := filepath.Join(dir, "bad.tar.gz")
	err = downloadArchive(context.Background(), server.Client(), distribution{
		Filename: "go.tar.gz",
		URL:      server.URL + "/bad-checksum",
		SHA256:   strings.Repeat("0", sha256.Size*2),
		Size:     int64(len(payload)),
	}, badPath)
	if err == nil {
		t.Fatal("expected checksum mismatch")
	}
	if _, statErr := os.Stat(badPath); !os.IsNotExist(statErr) {
		t.Fatalf("partial download was not removed: %v", statErr)
	}
}

func TestArchiveArch(t *testing.T) {
	if got := archiveArch("arm"); got != "armv6l" {
		t.Errorf("archiveArch(arm) = %q, want armv6l", got)
	}
	if got := archiveArch("amd64"); got != "amd64" {
		t.Errorf("archiveArch(amd64) = %q", got)
	}
}
