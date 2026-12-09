package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const (
	defaultReleasesURL  = "https://go.dev/dl/?mode=json"
	defaultDownloadBase = "https://go.dev/dl/"
	maxMetadataSize     = 8 << 20
)

type releaseFile struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"`
}

type release struct {
	Version string        `json:"version"`
	Stable  bool          `json:"stable"`
	Files   []releaseFile `json:"files"`
}

type distribution struct {
	Version  goVersion
	Filename string
	URL      string
	SHA256   string
	Size     int64
}

func latestDistribution(ctx context.Context, client *http.Client, releasesURL, downloadBase, goos, goarch string) (distribution, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releasesURL, nil)
	if err != nil {
		return distribution{}, fmt.Errorf("create release request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return distribution{}, fmt.Errorf("fetch Go releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return distribution{}, responseError("fetch Go releases", resp)
	}

	var releases []release
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxMetadataSize))
	if err := dec.Decode(&releases); err != nil {
		return distribution{}, fmt.Errorf("decode Go releases: %w", err)
	}

	var latest release
	var latestVersion goVersion
	found := false
	for _, r := range releases {
		if !r.Stable {
			continue
		}
		v, err := parseGoVersion(r.Version)
		if err != nil {
			continue
		}
		if !found || v.compare(latestVersion) > 0 {
			latest = r
			latestVersion = v
			found = true
		}
	}
	if !found {
		return distribution{}, fmt.Errorf("the Go release feed contains no stable releases")
	}

	wantArch := archiveArch(goarch)
	for _, f := range latest.Files {
		if f.Kind != "archive" || f.OS != goos || f.Arch != wantArch {
			continue
		}
		if !strings.HasSuffix(f.Filename, ".tar.gz") {
			continue
		}
		if f.SHA256 == "" {
			return distribution{}, fmt.Errorf("release %s has no SHA-256 checksum for %s/%s", latest.Version, goos, wantArch)
		}

		base, err := url.Parse(downloadBase)
		if err != nil {
			return distribution{}, fmt.Errorf("parse download base URL: %w", err)
		}
		ref, err := url.Parse(f.Filename)
		if err != nil {
			return distribution{}, fmt.Errorf("parse release filename %q: %w", f.Filename, err)
		}

		return distribution{
			Version:  latestVersion,
			Filename: f.Filename,
			URL:      base.ResolveReference(ref).String(),
			SHA256:   strings.ToLower(f.SHA256),
			Size:     f.Size,
		}, nil
	}

	return distribution{}, fmt.Errorf("Go %s has no installation archive for %s/%s", latest.Version, goos, wantArch)
}

func archiveArch(goarch string) string {
	// The official linux/arm archives are built for ARMv6 and run on later
	// ARM revisions too.
	if goarch == "arm" {
		return "armv6l"
	}
	return goarch
}

func downloadArchive(ctx context.Context, client *http.Client, d distribution, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.URL, nil)
	if err != nil {
		return fmt.Errorf("create download request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/octet-stream")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", d.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return responseError("download Go archive", resp)
	}

	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create download file: %w", err)
	}

	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hasher), resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("download Go archive: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("close downloaded archive: %w", closeErr)
	}
	if d.Size > 0 && n != d.Size {
		_ = os.Remove(dest)
		return fmt.Errorf("downloaded archive has size %d, expected %d", n, d.Size)
	}

	got := hex.EncodeToString(hasher.Sum(nil))
	if got != d.SHA256 {
		_ = os.Remove(dest)
		return fmt.Errorf("SHA-256 checksum mismatch for %s (got %s, want %s)", d.Filename, got, d.SHA256)
	}
	return nil
}

func responseError(action string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		return fmt.Errorf("%s: HTTP %s", action, resp.Status)
	}
	return fmt.Errorf("%s: HTTP %s: %s", action, resp.Status, detail)
}

func userAgent() string {
	return "upgrade-go/" + buildVersion
}
