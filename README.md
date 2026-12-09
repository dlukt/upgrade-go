# upgrade-go

`upgrade-go` is a small command-line tool that:

1. detects the currently installed Go version and `GOROOT`,
2. fetches the latest stable release from the official [Go downloads page](https://go.dev/dl/),
3. downloads the archive for the current platform and verifies its SHA-256 checksum,
4. safely replaces `GOROOT` with the new release, and
5. verifies the newly installed `go` binary.

It follows the official [Go installation instructions](https://go.dev/doc/install). The implementation uses only the Go standard library.

## Requirements

- Linux or macOS
- Write permission to the parent of `GOROOT` (usually `/usr/local`, so `sudo` is typically needed)
- Network access to `go.dev` and `dl.google.com`

## Build

```sh
git clone https://github.com/dlukt/upgrade-go.git
cd upgrade-go
go build -o upgrade-go .
```

Or install it directly:

```sh
go install github.com/dlukt/upgrade-go@latest
```

To make the locally built binary available to all users, install it into
`/usr/local/bin` (optional):

```sh
sudo install -m 0755 ./upgrade-go /usr/local/bin/upgrade-go
```

## Usage

Check whether an update is available without changing anything:

```sh
upgrade-go -check
```

Upgrade the Go installation:

```sh
sudo upgrade-go
```

Run non-interactively, for example from a script:

```sh
sudo upgrade-go -y
```

### Flags

```text
-check          Check for an update without installing it
-y, -yes        Install without asking for confirmation
-goroot path    Go installation directory to upgrade (default: detected GOROOT)
-version        Print the upgrade-go version and exit
```

### Example

```text
$ upgrade-go -check
Current: go1.27.4 (/usr/local/go)
Latest:  go1.27.5
Update available: go1.27.4 -> go1.27.5
```

An upgrade downloads the current platform's archive to a temporary directory next to `GOROOT`, verifies the checksum from the Go release metadata, extracts it, and swaps it into place. If verification fails, the previous installation is restored.

## Notes

- The tool intentionally installs the official archive itself instead of using a package manager.
- If your Go installation is managed by Homebrew, apt, or another package manager, prefer upgrading it through that package manager. Replacing its `GOROOT` directly may leave the package database out of sync.
- The latest stable version is read from `https://go.dev/dl/?mode=json`.
