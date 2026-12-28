// Package update replaces Dari for Windows, and the CLIs in its folder, with a
// newer release. Dari for Mac updates itself with Sparkle instead.
package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// key is the public half of the release key, also macos/Info.plist's
// SUPublicEDKey. A release names itself and its files' hashes in one signed
// file (scripts/sign-update.sh), so neither comes from the download host.
const (
	key       = "ZYDdkRDAebnAyFrrcQVctqIB0kCpcLuSSrYGph7O5SQ="
	releases  = "https://github.com/mupt-ai/dari-link/releases"
	feedName  = "dari-link-update.txt"
	header    = "Dari Link update v1 "
	sizeLimit = 200 << 20
)

// Files are what the app's folder holds, and all an update replaces.
var Files = []string{"Dari.exe", "bin/dari.exe", "bin/dlink.exe"}

var stable = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)

// Release is a verified release.
type Release struct {
	Version string
	hashes  map[string]string
}

// Client reads releases.
type Client struct {
	HTTP *http.Client
	Key  ed25519.PublicKey
	Arch string
}

func NewClient() Client {
	public, _ := base64.StdEncoding.DecodeString(key)
	return Client{HTTP: http.DefaultClient, Key: public, Arch: runtime.GOARCH}
}

// Newer is whether release a is newer than b. Neither is when b is a
// development build.
func Newer(a, b string) bool {
	x, y := stable.FindStringSubmatch(a), stable.FindStringSubmatch(strings.TrimPrefix(b, "v"))
	if x == nil || y == nil {
		return false
	}
	for i := 1; i < len(x); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// Latest is the newest stable release.
func (c Client) Latest(ctx context.Context) (Release, error) {
	data, err := c.download(ctx, releases+"/latest/download/"+feedName)
	if err != nil {
		return Release{}, err
	}
	line, body, _ := bytes.Cut(data, []byte("\n"))
	signature, err := base64.StdEncoding.DecodeString(string(line))
	if err != nil || len(c.Key) != ed25519.PublicKeySize || !ed25519.Verify(c.Key, body, signature) {
		return Release{}, errors.New("invalid Dari update signature")
	}
	lines := strings.Split(string(body), "\n")
	version, ok := strings.CutPrefix(lines[0], header)
	if !ok || !stable.MatchString(version) {
		return Release{}, errors.New("invalid Dari update version")
	}
	release := Release{Version: version, hashes: map[string]string{}}
	for _, line := range lines[1:] {
		if fields := strings.Fields(line); len(fields) == 2 {
			release.hashes[fields[1]] = fields[0]
		}
	}
	return release, nil
}

// Fetch downloads and verifies a release's files, by their names in Files.
func (c Client) Fetch(ctx context.Context, release Release) (map[string][]byte, error) {
	name := "Dari-" + release.Version + "-windows-" + c.Arch + ".zip"
	data, err := c.download(ctx, releases+"/download/v"+release.Version+"/"+name)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if want := release.hashes[name]; want == "" || want != hex.EncodeToString(sum[:]) {
		return nil, fmt.Errorf("signed checksum mismatch for %s", name)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, name := range Files {
		file, err := archive.Open(name)
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(file, sizeLimit+1))
		file.Close()
		if err != nil || len(content) == 0 || len(content) > sizeLimit {
			return nil, fmt.Errorf("cannot read %s in the Dari update", name)
		}
		files[name] = content
	}
	return files, nil
}

func (c Client) download(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", address, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, sizeLimit+1))
	if err == nil && len(data) > sizeLimit {
		err = errors.New("download exceeds the maximum size")
	}
	return data, err
}

// Installed is whether dir is the app's folder as its zip has it.
func Installed(dir string) bool {
	for _, name := range Files {
		if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Replace puts files in dir, all or none. A running program can be renamed but
// not overwritten on Windows, so each old file is moved aside and stays until
// the next update.
func Replace(dir string, files map[string][]byte) (err error) {
	next, old := func(path string) string { return path + ".new" }, func(path string) string { return path + ".old" }
	defer func() {
		for name := range files {
			_ = os.Remove(next(filepath.Join(dir, name)))
		}
	}()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(next(path), content, 0o755); err != nil {
			return err
		}
		if err := os.Remove(old(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	var moved []string
	defer func() {
		if err == nil {
			return
		}
		for _, path := range moved {
			_ = os.Remove(path)
			err = errors.Join(err, os.Rename(old(path), path))
		}
	}()
	for name := range files {
		path := filepath.Join(dir, name)
		if err := os.Rename(path, old(path)); err != nil {
			return err
		}
		moved = append(moved, path)
		if err := os.Rename(next(path), path); err != nil {
			return err
		}
	}
	return nil
}
