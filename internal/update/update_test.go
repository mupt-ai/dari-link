package update

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type host map[string][]byte

func (h host) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := h[r.URL.String()]
	if !ok {
		return nil, fmt.Errorf("unexpected download %s", r.URL)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func archive(t *testing.T, names ...string) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, name := range names {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, "new "+name)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestOnlyASignedCompleteReleaseIsFetched(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	feed, zipName := releases+"/latest/download/"+feedName, "Dari-1.2.3-windows-arm64.zip"
	address := releases + "/download/v1.2.3/" + zipName
	h := host{}
	c := Client{HTTP: &http.Client{Transport: h}, Key: public, Arch: "arm64"}
	publish := func(zipped []byte, body string) {
		if body == "" {
			body = fmt.Sprintf("%s1.2.3\n%x  %s\n", header, sha256.Sum256(zipped), zipName)
		}
		h[address] = zipped
		h[feed] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(body))) + "\n" + body)
	}
	fetch := func() (map[string][]byte, error) {
		release, err := c.Latest(t.Context())
		if err != nil {
			return nil, err
		}
		return c.Fetch(t.Context(), release)
	}
	good := archive(t, append([]string{"ignored"}, Files...)...)
	publish(good, "")
	files, err := fetch()
	if err != nil || len(files) != 3 || string(files["bin/dlink.exe"]) != "new bin/dlink.exe" {
		t.Fatalf("files = %q, %v", files, err)
	}
	h[address] = append(bytes.Clone(good), 'x')
	if _, err := fetch(); err == nil {
		t.Error("took a changed zip")
	}
	publish(good, "")
	h[feed] = append(h[feed], 'x')
	if _, err := fetch(); err == nil {
		t.Error("took a changed feed")
	}
	for _, body := range []string{"1.2.3\n", header + "1.2.3-rc1\n", "Dari update v1 1.2.3\n", header + "1.2.3\n"} {
		publish(good, body)
		if _, err := fetch(); err == nil {
			t.Errorf("took the feed %q", body)
		}
	}
	publish(archive(t, Files[:2]...), "")
	if _, err := fetch(); err == nil {
		t.Error("took an incomplete zip")
	}
}

func TestNewer(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want bool
	}{{"1.2.10", "1.2.9", true}, {"2.0.0", "v1.9.9", true}, {"1.2.3", "1.2.3", false}, {"1.2.2", "1.2.3", false}, {"1.2.3", "dev", false}, {"1.2.3", "0.0.0-dev", false}} {
		if got := Newer(test.a, test.b); got != test.want {
			t.Errorf("Newer(%s, %s) = %v", test.a, test.b, got)
		}
	}
}

// The tray and dlink run from the files being replaced.
func TestReplacesRunningProgramsAllOrNone(t *testing.T) {
	if os.Getenv("DLINK_TEST_WAIT") == "1" {
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, name := range Files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, program, 0o755); err != nil {
			t.Fatal(err)
		}
		files[name] = []byte("new")
		cmd := exec.Command(path, "-test.run=^TestReplacesRunningProgramsAllOrNone$")
		cmd.Env = append(os.Environ(), "DLINK_TEST_WAIT=1")
		ready, _ := cmd.StdoutPipe()
		stop, _ := cmd.StdinPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stop.Close(); _ = cmd.Wait() })
		if line, err := bufio.NewReader(ready).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
			t.Fatalf("%s did not start: %q %v", name, line, err)
		}
	}
	if !Installed(dir) {
		t.Fatal("not installed")
	}
	content := func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, name))
		return string(raw)
	}
	files["bin/missing.exe"] = []byte("new")
	if err := Replace(dir, files); err == nil {
		t.Fatal("replaced a file that is not there")
	}
	for _, name := range Files {
		if content(name) != string(program) {
			t.Fatalf("%s was not put back", name)
		}
	}
	delete(files, "bin/missing.exe")
	if err := Replace(dir, files); err != nil {
		t.Fatal(err)
	}
	for _, name := range Files {
		if content(name) != "new" {
			t.Fatalf("%s was not replaced", name)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(left) > 0 {
		t.Fatalf("left %v", left)
	}
}

func TestKeyIsTheMacAppsToo(t *testing.T) {
	info, err := os.ReadFile("../../macos/Info.plist")
	if err != nil || !strings.Contains(string(info), "<string>"+key+"</string>") {
		t.Fatal("release signing keys diverged", err)
	}
}
