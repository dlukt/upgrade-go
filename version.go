package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var goVersionRE = regexp.MustCompile(`^(\d+)\.(\d+)(?:\.(\d+))?((?:alpha|beta|rc)\d+)?$`)

// goVersion is a comparable Go release version such as go1.21.5 or go1.22rc1.
type goVersion struct {
	major      int
	minor      int
	patch      int
	prerelease string
	text       string
}

func parseGoVersion(s string) (goVersion, error) {
	original := strings.TrimSpace(s)
	s = strings.TrimPrefix(original, "go")
	m := goVersionRE.FindStringSubmatch(s)
	if m == nil {
		return goVersion{}, fmt.Errorf("invalid Go version %q", original)
	}

	major, err := strconv.Atoi(m[1])
	if err != nil {
		return goVersion{}, fmt.Errorf("invalid Go version %q: %w", original, err)
	}
	minor, err := strconv.Atoi(m[2])
	if err != nil {
		return goVersion{}, fmt.Errorf("invalid Go version %q: %w", original, err)
	}
	patch := 0
	if m[3] != "" {
		patch, err = strconv.Atoi(m[3])
		if err != nil {
			return goVersion{}, fmt.Errorf("invalid Go version %q: %w", original, err)
		}
	}

	return goVersion{
		major:      major,
		minor:      minor,
		patch:      patch,
		prerelease: m[4],
		text:       s,
	}, nil
}

func parseGoVersionOutput(output string) (goVersion, error) {
	for _, field := range strings.Fields(output) {
		if !strings.HasPrefix(field, "go") {
			continue
		}
		if v, err := parseGoVersion(field); err == nil {
			return v, nil
		}
	}
	return goVersion{}, fmt.Errorf("could not find a Go version in %q", strings.TrimSpace(output))
}

func (v goVersion) String() string {
	return "go" + v.text
}

// compare returns -1 when v is older than other, 0 when they are equal, and 1
// when v is newer than other.
func (v goVersion) compare(other goVersion) int {
	if c := compareInt(v.major, other.major); c != 0 {
		return c
	}
	if c := compareInt(v.minor, other.minor); c != 0 {
		return c
	}
	if c := compareInt(v.patch, other.patch); c != 0 {
		return c
	}
	return comparePrerelease(v.prerelease, other.prerelease)
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}

	aKind, aNum := splitPrerelease(a)
	bKind, bNum := splitPrerelease(b)
	if c := compareInt(prereleaseRank(aKind), prereleaseRank(bKind)); c != 0 {
		return c
	}
	return compareInt(aNum, bNum)
}

func splitPrerelease(s string) (string, int) {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	n, _ := strconv.Atoi(s[i:])
	return s[:i], n
}

func prereleaseRank(kind string) int {
	switch kind {
	case "alpha":
		return 0
	case "beta":
		return 1
	case "rc":
		return 2
	default:
		return 3
	}
}
