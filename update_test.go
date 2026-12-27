package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestNewerTag(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.3.2", "v0.3.1", true}, {"v0.10.0", "v0.9.9", true}, {"v1.0.0", "v0.99.99", true},
		{"v0.3.1", "v0.3.1", false}, {"v0.3.0", "v0.3.1", false}, {"v0.3.2", "", false}, {"0.3.2", "v0.3.1", false}, {"v0.03.2", "v0.3.1", false},
	} {
		if got := newerTag(c.a, c.b); got != c.want {
			t.Errorf("newerTag(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

type updateFixture struct {
	t      *testing.T
	key    ed25519.PrivateKey
	files  map[string][]byte
	server *httptest.Server
}

func newUpdateFixture(t *testing.T) *updateFixture {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	f := &updateFixture{t: t, key: key, files: map[string][]byte{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := f.files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *updateFixture) updater(goos, current string) updater {
	return updater{client: f.server.Client(), base: f.server.URL + "/", key: f.key.Public().(ed25519.PublicKey),
		current: current, goos: goos, goarch: "amd64", verifyApp: func(string) error { return nil }}
}

// publish stores a package ZIP and a signed index naming it.
func (f *updateFixture) publish(goos, version string, entries map[string]string, signer ed25519.PrivateKey) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range entries {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if strings.HasSuffix(name, "/") {
			h.SetMode(os.ModeDir | 0755)
		} else {
			h.SetMode(0755)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			f.t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	z.Close()
	archive := "aibj-connect-" + goos + ".zip"
	f.files[archive] = buf.Bytes()
	sum := sha256.Sum256(buf.Bytes())
	payload, _ := json.Marshal(map[string]any{"version": version, "notes": "修复若干问题\x07",
		"files": map[string]string{goos: archive}, "sha256": map[string]string{goos: hex.EncodeToString(sum[:])}})
	if signer == nil {
		signer = f.key
	}
	f.files["latest.json"], _ = json.Marshal(signedIndex{base64.StdEncoding.EncodeToString(payload),
		base64.StdEncoding.EncodeToString(ed25519.Sign(signer, payload))})
}

func manifestFor(bins map[string]string) string {
	var lines []string
	for name, body := range bins {
		sum := sha256.Sum256([]byte(body))
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+name)
	}
	return strings.Join(lines, "\n") + "\n"
}

func windowsPackage(version string) map[string]string {
	bin := "helper " + version
	p := "aibj-connect-windows/"
	return map[string]string{
		p + "AIBJ Connect.exe": "launcher " + version, p + "install-windows.ps1": "ps1 " + version,
		p + "bin/aibj-connect-amd64.exe": bin, p + "SHA256SUMS": manifestFor(map[string]string{"bin/aibj-connect-amd64.exe": bin}),
		p + "media/README.txt": "readme " + version,
	}
}

func writeTree(t *testing.T, root string, entries map[string]string, strip string) {
	for name, body := range entries {
		path := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(name, strip)))
		os.MkdirAll(filepath.Dir(path), 0755)
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUpdateCheckRequiresSignature(t *testing.T) {
	f := newUpdateFixture(t)
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), nil)
	if idx, newer, err := f.updater("windows", "v0.3.1").check(context.Background()); err != nil || !newer || idx.Version != "v0.3.2" || idx.Notes != "修复若干问题" {
		t.Fatal(idx, newer, err)
	}
	if _, newer, err := f.updater("windows", "v0.3.2").check(context.Background()); err != nil || newer {
		t.Fatal("same version offered", newer, err)
	}
	if _, newer, err := f.updater("windows", "").check(context.Background()); err != nil || newer {
		t.Fatal("local build checked for updates", newer, err)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), other)
	if _, newer, err := f.updater("windows", "v0.3.1").check(context.Background()); err == nil || newer {
		t.Fatal("foreign signature accepted")
	}
}

func TestUpdateReplacesWindowsPackage(t *testing.T) {
	f := newUpdateFixture(t)
	root := t.TempDir()
	writeTree(t, root, windowsPackage("v0.3.1"), "aibj-connect-windows/")
	os.WriteFile(filepath.Join(root, "media", "Codex.msix"), []byte("offline"), 0644)
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), nil)
	u := f.updater("windows", "v0.3.1")
	var refreshed string
	u.refreshHelper = func(bin string) error { refreshed = bin; return nil }
	launcher := filepath.Join(root, "AIBJ Connect.exe")
	got, err := u.apply(context.Background(), launcher, func(int, string) {})
	if err != nil || got != launcher || refreshed != filepath.Join(root, "bin") {
		t.Fatal(got, refreshed, err)
	}
	for name, want := range map[string]string{"AIBJ Connect.exe": "launcher v0.3.2", "bin/aibj-connect-amd64.exe": "helper v0.3.2", "media/Codex.msix": "offline"} {
		if b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(name))); string(b) != want {
			t.Errorf("%s = %q", name, b)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(root, ".aibj-*")); len(left) != 0 {
		t.Fatal("left behind", left)
	}
}

func TestUpdateKeepsFilesOnBadPackage(t *testing.T) {
	f := newUpdateFixture(t)
	root := t.TempDir()
	writeTree(t, root, windowsPackage("v0.3.1"), "aibj-connect-windows/")
	launcher := filepath.Join(root, "AIBJ Connect.exe")
	bad := windowsPackage("v0.3.2")
	bad["aibj-connect-windows/bin/aibj-connect-amd64.exe"] = "tampered"
	traversal := windowsPackage("v0.3.2")
	traversal["aibj-connect-windows/../evil.exe"] = "x"
	for name, entries := range map[string]map[string]string{"manifest mismatch": bad, "path traversal": traversal} {
		f.publish("windows", "v0.3.2", entries, nil)
		if _, err := f.updater("windows", "v0.3.1").apply(context.Background(), launcher, func(int, string) {}); err == nil {
			t.Fatal(name, "accepted")
		}
	}
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), nil)
	f.files["aibj-connect-windows.zip"] = append(f.files["aibj-connect-windows.zip"], 'x')
	if _, err := f.updater("windows", "v0.3.1").apply(context.Background(), launcher, func(int, string) {}); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	if b, _ := os.ReadFile(launcher); string(b) != "launcher v0.3.1" {
		t.Fatal("launcher changed", string(b))
	}
	if _, err := os.Stat(filepath.Join(root, "..", "evil.exe")); err == nil {
		t.Fatal("wrote outside the package")
	}
}

func TestUpdateReplacesStandaloneMacApp(t *testing.T) {
	f := newUpdateFixture(t)
	apps := t.TempDir()
	app := filepath.Join(apps, "AIBJ Connect.app")
	writeTree(t, app, map[string]string{"Contents/MacOS/AIBJConnect": "old", "Contents/Resources/bin/aibj-connect-amd64": "old helper"}, "")
	p := "aibj-connect-darwin/"
	bin := "new helper"
	f.publish("darwin", "v0.3.2", map[string]string{
		p + "AIBJ Connect.app/Contents/MacOS/AIBJConnect": "new", p + "AIBJ Connect.app/Contents/Resources/bin/aibj-connect-amd64": bin,
		p + "bin/aibj-connect-amd64": bin, p + "SHA256SUMS": manifestFor(map[string]string{"bin/aibj-connect-amd64": bin}),
		p + "install-macos.command": "cmd",
	}, nil)
	u := f.updater("darwin", "v0.3.1")
	var refreshed string
	u.refreshHelper = func(b string) error { refreshed = b; return nil }
	got, err := u.apply(context.Background(), app, func(int, string) {})
	if err != nil || got != app || refreshed != filepath.Join(app, "Contents", "Resources", "bin") {
		t.Fatal(got, refreshed, err)
	}
	if b, _ := os.ReadFile(filepath.Join(app, "Contents", "MacOS", "AIBJConnect")); string(b) != "new" {
		t.Fatal("app not replaced", string(b))
	}
	if entries, _ := os.ReadDir(apps); len(entries) != 1 {
		t.Fatal("extra files next to the app", entries)
	}
}

func TestUpdateSwapsLauncherLast(t *testing.T) {
	f := newUpdateFixture(t)
	root := t.TempDir()
	writeTree(t, root, windowsPackage("v0.3.1"), "aibj-connect-windows/")
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), nil)
	u := f.updater("windows", "v0.3.1")
	var placed []string
	u.rename = func(from, to string) error {
		if rel, err := filepath.Rel(root, to); err == nil && !strings.HasPrefix(rel, ".aibj-") {
			placed = append(placed, filepath.ToSlash(rel))
		}
		return os.Rename(from, to)
	}
	var steps []int
	if _, err := u.apply(context.Background(), filepath.Join(root, "AIBJ Connect.exe"), func(p int, _ string) { steps = append(steps, p) }); err != nil {
		t.Fatal(err)
	}
	// An open launcher window treats a new launcher on disk as a finished update.
	if len(placed) == 0 || placed[len(placed)-1] != "AIBJ Connect.exe" {
		t.Fatal("launcher was not placed last:", placed)
	}
	if steps[0] != 0 || steps[len(steps)-1] != 100 {
		t.Fatal("progress", steps)
	}
	for i := 1; i < len(steps); i++ {
		if steps[i] < steps[i-1] {
			t.Fatal("progress went back", steps)
		}
	}
}

func TestUpdateRunsOncePerFolder(t *testing.T) {
	f := newUpdateFixture(t)
	root := t.TempDir()
	writeTree(t, root, windowsPackage("v0.3.1"), "aibj-connect-windows/")
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), nil)
	launcher := filepath.Join(root, "AIBJ Connect.exe")
	u := f.updater("windows", "v0.3.1")
	u.lockDir = t.TempDir()
	release, err := u.lock(root)
	if err != nil {
		t.Fatal(err)
	}
	if !u.prepareCheck(launcher) {
		t.Fatal("check did not see the running update")
	}
	if _, err := u.apply(context.Background(), launcher, func(int, string) {}); !errors.Is(err, errUpdateBusy) {
		t.Fatal("second update ran:", err)
	}
	if b, _ := os.ReadFile(launcher); string(b) != "launcher v0.3.1" {
		t.Fatal("second update changed files")
	}
	release()
	if u.prepareCheck(launcher) {
		t.Fatal("lock outlived its holder")
	}
	if _, err := u.apply(context.Background(), launcher, func(int, string) {}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateDownloadRetries(t *testing.T) {
	f := newUpdateFixture(t)
	root := t.TempDir()
	writeTree(t, root, windowsPackage("v0.3.1"), "aibj-connect-windows/")
	f.publish("windows", "v0.3.2", windowsPackage("v0.3.2"), nil)
	good := f.files["aibj-connect-windows.zip"]
	var requests int
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "aibj-connect-windows.zip" {
			w.Write(f.files[name])
			return
		}
		requests++
		switch requests {
		case 1:
			w.WriteHeader(http.StatusBadGateway)
		case 2: // The connection drops halfway.
			w.Header().Set("Content-Length", strconv.Itoa(len(good)))
			w.Write(good[:len(good)/2])
			if hj, ok := w.(http.Hijacker); ok {
				if c, _, err := hj.Hijack(); err == nil {
					c.Close()
				}
			}
		default:
			w.Header().Set("Content-Length", strconv.Itoa(len(good)))
			w.Write(good)
		}
	})
	u := f.updater("windows", "v0.3.1")
	if _, err := u.apply(context.Background(), filepath.Join(root, "AIBJ Connect.exe"), func(int, string) {}); err != nil || requests != 3 {
		t.Fatal(requests, err)
	}
	// A wrong digest is final: retrying would fetch the same wrong file.
	writeTree(t, root, windowsPackage("v0.3.1"), "aibj-connect-windows/")
	requests = 2
	good = append(good, 'x')
	if _, err := u.apply(context.Background(), filepath.Join(root, "AIBJ Connect.exe"), func(int, string) {}); err == nil || requests != 3 {
		t.Fatal("digest mismatch retried or accepted", requests, err)
	}
}
