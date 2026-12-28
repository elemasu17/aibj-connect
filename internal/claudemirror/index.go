// Package claudemirror defines the signed installer catalog shared by the
// publisher and the helper. Installer names never contain paths or URLs.
package claudemirror

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

const Purpose = "claude-desktop-v1"

var (
	version   = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,6}\.[0-9]{1,6}$`)
	fileName  = regexp.MustCompile(`^Claude-[0-9a-f]{40}(-offline)?\.(msix|dmg)$`)
	platforms = []string{"darwin/universal/dmg", "win32/x64/msix", "win32/arm64/msix",
		"darwin/x64/offline", "darwin/arm64/offline", "win32/x64/offline", "win32/arm64/offline"}
	invalid = errors.New("Claude 安装包索引无效")
)

type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type Index struct {
	Purpose string          `json:"purpose"`
	Version string          `json:"version"`
	Files   map[string]File `json:"files"`
}
type envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

func (i Index) validate() error {
	if i.Purpose != Purpose || !version.MatchString(i.Version) || len(i.Files) != len(platforms) {
		return invalid
	}
	for _, p := range platforms {
		f := i.Files[p]
		suffix := ".msix"
		if strings.HasPrefix(p, "darwin/") {
			suffix = ".dmg"
		}
		if strings.HasSuffix(p, "/offline") {
			suffix = "-offline" + suffix
		} else if strings.Contains(f.Name, "-offline") {
			return invalid
		}
		if !fileName.MatchString(f.Name) || !strings.HasSuffix(f.Name, suffix) || f.Size <= 0 || f.Size > 4<<30 || len(f.SHA256) != 64 || strings.Trim(f.SHA256, "0123456789abcdef") != "" {
			return invalid
		}
	}
	return nil
}

func Sign(raw []byte, key ed25519.PrivateKey) ([]byte, error) {
	var i Index
	if json.Unmarshal(raw, &i) != nil || i.validate() != nil {
		return nil, invalid
	}
	payload, err := json.Marshal(i)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{payload, ed25519.Sign(key, payload)})
}

func Verify(raw []byte, public string) (Index, error) {
	key, err := base64.StdEncoding.DecodeString(public)
	var e envelope
	if err != nil || len(key) != ed25519.PublicKeySize || json.Unmarshal(raw, &e) != nil || !ed25519.Verify(key, e.Payload, e.Signature) {
		return Index{}, errors.New("Claude 安装包索引签名无效")
	}
	var i Index
	if json.Unmarshal(e.Payload, &i) != nil || i.validate() != nil {
		return Index{}, invalid
	}
	return i, nil
}
