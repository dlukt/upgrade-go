package main

import "testing"

func TestParseGoVersion(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"go1.27.4", "go1.27.4"},
		{"1.21", "go1.21"},
		{"go1.22rc1", "go1.22rc1"},
		{"go1.20beta2", "go1.20beta2"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := parseGoVersion(tt.input)
			if err != nil {
				t.Fatalf("parseGoVersion(%q): %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Fatalf("parseGoVersion(%q) = %s, want %s", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseGoVersionRejectsInvalid(t *testing.T) {
	for _, input := range []string{"", "go", "go1", "go1.x", "go1.21.1.2", "devel go1.28-abc"} {
		if _, err := parseGoVersion(input); err == nil {
			t.Errorf("parseGoVersion(%q) succeeded, want error", input)
		}
	}
}

func TestParseGoVersionOutput(t *testing.T) {
	got, err := parseGoVersionOutput("go version go1.27.5 linux/amd64\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != "go1.27.5" {
		t.Fatalf("got %s, want go1.27.5", got)
	}
}

func TestGoVersionCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"go1.27.5", "go1.27.4", 1},
		{"go1.27.4", "go1.27.5", -1},
		{"go1.27.4", "go1.27.4", 0},
		{"go1.21", "go1.21.0", 0},
		{"go1.22", "go1.21.9", 1},
		{"go1.22rc1", "go1.22", -1},
		{"go1.22rc2", "go1.22rc1", 1},
		{"go1.22beta3", "go1.22rc1", -1},
	}
	for _, tt := range tests {
		a, err := parseGoVersion(tt.a)
		if err != nil {
			t.Fatal(err)
		}
		b, err := parseGoVersion(tt.b)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.compare(b); got != tt.want {
			t.Errorf("%s.compare(%s) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}
