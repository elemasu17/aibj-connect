package main

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"aibj.cc/tools/aibj-connect/internal/updatekey"
)

// buildVersion is the release tag, set by build.sh with -X main.buildVersion.
// Local builds leave it empty and never update themselves.
var buildVersion string

// The release workflow signs latest.json with the private half of this key.
// Anyone who can write the bucket or the edge still cannot push an update.
const (
	updateBase     = "https://aibj.me/downloads/connect/"
	maxUpdateIndex = 64 << 10
	maxUpdateZip   = 256 << 20
	maxUpdateFiles = 512 << 20
	launcherApp    = "AIBJ Connect.app"
	launcherExe    = "AIBJ Connect.exe"
)

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$`)

type signedIndex struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

type updateIndex struct {
	Version string            `json:"version"`
	Notes   string            `json:"notes"`
	Files   map[string]string `json:"files"`
	SHA256  map[string]string `json:"sha256"`
}

func tagParts(tag string) ([3]int, bool) {
	var out [3]int
	m := releaseTag.FindStringSubmatch(tag)
	if m == nil {
		return out, false
	}
	for i := range out {
		out[i], _ = strconv.Atoi(m[i+1])
	}
	return out, true
}

// newerTag reports whether tag a is a later release than tag b.
func newerTag(a, b string) bool {
	x, okA := tagParts(a)
	y, okB := tagParts(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

type updater struct {
	client        *http.Client
	base          string
	key           ed25519.PublicKey
	current       string
	goos, goarch  string
	verifyApp     func(app string) error
	refreshHelper func(bin string) error
	rename        func(from, to string) error
	lockDir       string        // holds one lock file per package folder
	retryDelay    time.Duration // between download attempts
}

func defaultUpdater() updater {
	key, _ := base64.StdEncoding.DecodeString(updatekey.Public)
	u := updater{
		client: &http.Client{Timeout: 15 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		base: updateBase, key: key, current: buildVersion, goos: runtime.GOOS, goarch: runtime.GOARCH,
		verifyApp: func(app string) error {
			return exec.Command("/usr/bin/codesign", "--verify", "--strict", app).Run()
		},
	}
	u.refreshHelper = u.refreshInstalledHelper
	u.rename = renameRetry
	u.retryDelay = 2 * time.Second
	if dir, err := os.UserCacheDir(); err == nil {
		u.lockDir = filepath.Join(dir, "aibj-connect")
	}
	return u
}

var errUpdateBusy = errors.New("上一次更新还在进行，请等它完成后重新打开助手")

// lock allows one update per package folder at a time. The OS drops the lock
// when the process exits, so a closed or crashed update never blocks the next.
// Without a writable cache folder updates run unlocked, as before.
func (u updater) lock(root string) (func(), error) {
	none := func() {}
	if u.lockDir == "" || os.MkdirAll(u.lockDir, 0700) != nil {
		return none, nil
	}
	key := root
	if u.goos == "windows" {
		key = strings.ToLower(key)
	}
	f, err := os.OpenFile(filepath.Join(u.lockDir, "update-"+digest([]byte(key))[:16]+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return none, nil
	}
	if err := tryLock(f); err != nil {
		f.Close()
		if errors.Is(err, errUpdateBusy) {
			return nil, err
		}
		return none, nil
	}
	return func() { f.Close() }, nil
}

// renameRetry rides out the moment antivirus, Explorer or a launcher check
// holds a file on Windows, before the update gives up and restores the old files.
func renameRetry(from, to string) error {
	err := os.Rename(from, to)
	for i := 0; err != nil && i < 10; i++ {
		time.Sleep(200 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}

func (u updater) archive() string { return "aibj-connect-" + u.goos + ".zip" }

func (u updater) fetch(ctx context.Context, name string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.base+name, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	res, err := u.client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接更新服务器")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新服务器返回 HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, errors.New("更新信息下载中断")
	}
	if int64(len(b)) > limit {
		return nil, errors.New("更新信息过大")
	}
	return b, nil
}

// check returns the signed index and whether it names a later release.
func (u updater) check(ctx context.Context) (updateIndex, bool, error) {
	var idx updateIndex
	if !releaseTag.MatchString(u.current) {
		return idx, false, nil
	}
	raw, err := u.fetch(ctx, "latest.json", maxUpdateIndex)
	if err != nil {
		return idx, false, err
	}
	// One file carries the index and its signature, so an overwrite in
	// progress can never pair a new index with an old signature.
	var env signedIndex
	if json.Unmarshal(raw, &env) != nil {
		return idx, false, errors.New("更新信息格式无效，已忽略")
	}
	body, err1 := base64.StdEncoding.DecodeString(env.Payload)
	sig, err2 := base64.StdEncoding.DecodeString(env.Signature)
	if err1 != nil || err2 != nil || len(sig) != ed25519.SignatureSize || len(u.key) != ed25519.PublicKeySize || !ed25519.Verify(u.key, body, sig) {
		return idx, false, errors.New("更新信息的签名无效，已忽略")
	}
	if json.Unmarshal(body, &idx) != nil || !releaseTag.MatchString(idx.Version) ||
		idx.Files[u.goos] != u.archive() || !validDigest(idx.SHA256[u.goos]) {
		return idx, false, errors.New("更新信息格式无效，已忽略")
	}
	idx.Notes = cleanNotes(idx.Notes)
	return idx, newerTag(idx.Version, u.current), nil
}

func validDigest(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

// Notes go into a dialog; keep them short and free of control characters.
func cleanNotes(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= 300 {
			b.WriteString("…")
			break
		}
		if r == '\n' || !unicode.IsControl(r) {
			b.WriteRune(r)
			n++
		}
	}
	return strings.TrimSpace(b.String())
}

// layout finds what to replace for a launcher path. A full package keeps the
// launcher beside bin/ and SHA256SUMS. On macOS the app may also stand alone,
// for example after being moved to /Applications.
func (u updater) layout(launcher string) (root string, whole bool, err error) {
	if !filepath.IsAbs(launcher) {
		return "", false, errors.New("助手路径无效")
	}
	root = filepath.Dir(launcher)
	script := "install-windows.ps1"
	if u.goos == "darwin" {
		script = "install-macos.command"
		if info, e := os.Stat(launcher); e != nil || !info.IsDir() || filepath.Ext(launcher) != ".app" {
			return "", false, errors.New("找不到助手应用")
		}
	} else if filepath.Base(launcher) != launcherExe {
		return "", false, errors.New("找不到助手程序")
	}
	whole = true
	for _, name := range []string{"SHA256SUMS", "bin", script} {
		if _, e := os.Stat(filepath.Join(root, name)); e != nil {
			whole = false
		}
	}
	if !whole && u.goos != "darwin" {
		return "", false, errors.New("助手文件夹不完整，请重新下载完整的 ZIP")
	}
	return root, whole, nil
}

// prepareCheck reports whether an update is already running in the launcher's
// folder. Otherwise it removes folders a finished or interrupted update left
// behind; Windows keeps a running EXE locked, so a later start finishes the job.
func (u updater) prepareCheck(launcher string) (busy bool) {
	root, _, err := u.layout(launcher)
	if err != nil {
		return false
	}
	release, err := u.lock(root)
	if err != nil {
		return true
	}
	defer release()
	for _, pattern := range []string{".aibj-old-*", ".aibj-update-*"} {
		matches, _ := filepath.Glob(filepath.Join(root, pattern))
		for _, m := range matches {
			if info, e := os.Lstat(m); e == nil && info.IsDir() && time.Since(info.ModTime()) > time.Minute {
				os.RemoveAll(m)
			}
		}
	}
	return false
}

// apply downloads the signed release, swaps it into place and returns the
// path of the new launcher. Any failure before the swap leaves the old files.
func (u updater) apply(ctx context.Context, launcher string, report func(percent int, text string)) (string, error) {
	root, whole, err := u.layout(launcher)
	if err != nil {
		return "", err
	}
	release, err := u.lock(root)
	if err != nil {
		return "", err
	}
	defer release()
	rename := u.rename
	if rename == nil {
		rename = os.Rename
	}
	idx, newer, err := u.check(ctx)
	if err != nil {
		return "", err
	}
	if !newer {
		return "", errors.New("已是最新版本")
	}
	stage, err := os.MkdirTemp(root, ".aibj-update-")
	if err != nil {
		return "", errors.New("助手所在文件夹不可写，请把助手解压到自己的文件夹后再更新")
	}
	defer os.RemoveAll(stage)
	downloading := "正在下载 " + idx.Version + "…"
	report(0, downloading)
	zipPath := filepath.Join(stage, "update.zip")
	shown := 0
	err = u.download(ctx, zipPath, idx.SHA256[u.goos], func(done, total int64) {
		if total <= 0 || done > total {
			return
		}
		if p := int(done * 100 / total); p > shown {
			shown = p
			report(p*9/10, fmt.Sprintf("%s %d%%", downloading, p))
		}
	})
	if err != nil {
		return "", err
	}
	report(92, "正在核对更新包…")
	if err := u.extract(zipPath, filepath.Join(stage, "new")); err != nil {
		return "", err
	}
	newRoot := filepath.Join(stage, "new", "aibj-connect-"+u.goos)
	if err := checkManifest(newRoot); err != nil {
		return "", err
	}
	newLauncher := filepath.Join(newRoot, launcherExe)
	if u.goos == "darwin" {
		newLauncher = filepath.Join(newRoot, launcherApp)
	}
	if _, err := os.Stat(newLauncher); err != nil {
		return "", errors.New("更新包缺少助手程序")
	}
	if u.goos == "darwin" && u.verifyApp != nil {
		if err := u.verifyApp(newLauncher); err != nil {
			return "", errors.New("更新包中的应用签名无效")
		}
	}
	// Replace the app bundle as one unit so its code signature stays sealed.
	// Elsewhere replace file by file, which keeps files users added, such as
	// an offline installer in media/.
	type unit struct{ src, dst string }
	var units []unit
	if !whole {
		units = []unit{{newLauncher, launcher}}
	} else {
		var last []unit
		err = filepath.WalkDir(newRoot, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(newRoot, p)
			if rel == "." {
				return nil
			}
			if rel == launcherApp || rel == launcherExe {
				last = append(last, unit{p, filepath.Join(root, rel)})
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				units = append(units, unit{p, filepath.Join(root, rel)})
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		// The launcher goes last. A launcher window that is already open treats
		// a new launcher on disk as a finished update and reopens it, so the new
		// launcher must not appear before every other file is in place.
		units = append(units, last...)
	}
	report(96, "正在替换助手文件…")
	trash, err := os.MkdirTemp(root, ".aibj-old-")
	if err != nil {
		return "", err
	}
	type move struct{ from, to string }
	var done []move
	undo := func() {
		for i := len(done) - 1; i >= 0; i-- {
			rename(done[i].to, done[i].from)
		}
	}
	for i, x := range units {
		if _, err := os.Lstat(x.dst); err == nil {
			old := filepath.Join(trash, strconv.Itoa(i))
			if err := rename(x.dst, old); err != nil {
				undo()
				return "", fmt.Errorf("无法替换 %s，请关闭正在使用它的程序后重试", filepath.Base(x.dst))
			}
			done = append(done, move{x.dst, old})
		}
		if err := os.MkdirAll(filepath.Dir(x.dst), 0755); err != nil {
			undo()
			return "", err
		}
		if err := rename(x.src, x.dst); err != nil {
			undo()
			return "", fmt.Errorf("无法替换 %s，请关闭正在使用它的程序后重试", filepath.Base(x.dst))
		}
		done = append(done, move{x.src, x.dst})
	}
	os.RemoveAll(trash)
	result := filepath.Join(root, launcherExe)
	bin := filepath.Join(root, "bin")
	if u.goos == "darwin" {
		result = filepath.Join(root, launcherApp)
		if !whole {
			result = launcher
			bin = filepath.Join(launcher, "Contents", "Resources", "bin")
		}
	}
	if u.refreshHelper != nil {
		// Codex and Claude call the per-user copy; a failure leaves the old one working.
		u.refreshHelper(bin)
	}
	report(100, "更新完成")
	return result, nil
}

// download tries up to three times. Dropped connections and server errors
// are retried; a wrong digest or size is not.
func (u updater) download(ctx context.Context, dest, want string, progress func(done, total int64)) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(time.Duration(attempt) * u.retryDelay):
			}
		}
		var again bool
		if again, err = u.downloadOnce(ctx, dest, want, progress); err == nil || !again {
			return err
		}
	}
	return err
}

func (u updater) downloadOnce(ctx context.Context, dest, want string, progress func(done, total int64)) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.base+u.archive(), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	res, err := u.client.Do(req)
	if err != nil {
		return ctx.Err() == nil, errors.New("无法下载更新包，请稍后再试")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode >= 500, fmt.Errorf("更新包下载失败：HTTP %d", res.StatusCode)
	}
	os.Remove(dest)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	h := sha256.New()
	count := &countWriter{total: res.ContentLength, report: progress}
	n, err := io.Copy(io.MultiWriter(f, h, count), io.LimitReader(res.Body, maxUpdateZip+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return ctx.Err() == nil, errors.New("更新包下载中断，请稍后再试")
	}
	if n > maxUpdateZip {
		return false, errors.New("更新包过大")
	}
	// A release published between reading the index and this download also
	// lands here; the next check picks up the matching index.
	if hex.EncodeToString(h.Sum(nil)) != want {
		return false, errors.New("更新包校验失败，请稍后再试")
	}
	return false, nil
}

type countWriter struct {
	done, total int64
	report      func(done, total int64)
}

func (w *countWriter) Write(p []byte) (int, error) {
	w.done += int64(len(p))
	if w.report != nil {
		w.report(w.done, w.total)
	}
	return len(p), nil
}

func (u updater) extract(zipPath, dest string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("更新包无法解压")
	}
	defer r.Close()
	prefix := "aibj-connect-" + u.goos + "/"
	var total uint64
	for _, f := range r.File {
		name := f.Name
		clean := filepath.ToSlash(filepath.Clean(name))
		if !strings.HasPrefix(name, prefix) || strings.Contains(name, "\\") || strings.HasPrefix(clean, "/") ||
			strings.Split(clean, "/")[0] != strings.TrimSuffix(prefix, "/") || strings.Contains("/"+clean+"/", "/../") {
			return errors.New("更新包含有无效路径")
		}
		mode := f.Mode()
		target := filepath.Join(dest, filepath.FromSlash(clean))
		if mode.IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() {
			return errors.New("更新包含有不支持的文件类型")
		}
		total += f.UncompressedSize64
		if total > maxUpdateFiles {
			return errors.New("更新包解压后过大")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		perm := os.FileMode(0644)
		if mode&0111 != 0 {
			perm = 0755
		}
		in, err := f.Open()
		if err != nil {
			return errors.New("更新包无法解压")
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, io.LimitReader(in, int64(f.UncompressedSize64)+1))
		in.Close()
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return errors.New("更新包无法解压")
		}
	}
	return nil
}

// checkManifest confirms the helpers match the package's own SHA256SUMS.
func checkManifest(root string) error {
	b, err := os.ReadFile(filepath.Join(root, "SHA256SUMS"))
	if err != nil {
		return errors.New("更新包缺少校验清单")
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || !validDigest(digest) || !strings.HasPrefix(name, "bin/") || strings.Contains(name, "..") {
			return errors.New("更新包的校验清单无效")
		}
		got, err := installerDigest(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || got != digest {
			return errors.New("更新包中的助手与校验清单不符")
		}
		count++
	}
	if count == 0 {
		return errors.New("更新包的校验清单为空")
	}
	return nil
}

func (u updater) refreshInstalledHelper(bin string) error {
	dest, err := installedHelperPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dest); err != nil {
		return err
	}
	ext := ""
	if u.goos == "windows" {
		ext = ".exe"
	}
	src, err := os.Open(filepath.Join(bin, "aibj-connect-"+u.goarch+ext))
	if err != nil {
		return err
	}
	defer src.Close()
	f, err := os.CreateTemp(filepath.Dir(dest), ".aibj-helper-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = io.Copy(f, src); err == nil {
		err = f.Chmod(0700)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), dest)
}

func runUpdate(action string, args []string) error {
	if len(args) != 1 || !filepath.IsAbs(args[0]) {
		return errors.New("请从助手窗口检查更新")
	}
	u := defaultUpdater()
	if action == "update-check" {
		if u.prepareCheck(args[0]) {
			// An earlier update is still running here; the launcher waits for it.
			return json.NewEncoder(os.Stdout).Encode(map[string]bool{"updating": true})
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		idx, newer, err := u.check(ctx)
		if err != nil || !newer {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"version": idx.Version, "notes": idx.Notes})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	// Progress lines are "percent<TAB>text"; an error, if any, is the last line.
	path, err := u.apply(ctx, args[0], func(p int, s string) { fmt.Fprintf(os.Stderr, "%d\t%s\n", p, s) })
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, path)
	return nil
}
