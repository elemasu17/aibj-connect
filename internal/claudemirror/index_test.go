package claudemirror

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCatalogTrustAndPurpose(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := base64.StdEncoding.EncodeToString(pub)
	m := Index{Purpose: Purpose, Version: "20.3155.2", Files: map[string]File{}}
	for n, p := range platforms {
		suffix := ".msix"
		if strings.HasPrefix(p, "darwin/") {
			suffix = ".dmg"
		}
		if strings.HasSuffix(p, "/offline") {
			suffix = "-offline" + suffix
		}
		m.Files[p] = File{Name: fmt.Sprintf("Claude-%040x%s", n, suffix), Size: 2598224816, SHA256: strings.Repeat("ab", 32)}
	}
	raw, _ := json.Marshal(m)
	signed, err := Sign(raw, key)
	if err != nil {
		t.Fatal(err)
	}
	index, err := Verify(signed, public)
	if err != nil || index.Version != m.Version || len(index.Files) != 7 {
		t.Fatal(err, index)
	}
	var e envelope
	if err := json.Unmarshal(signed, &e); err != nil {
		t.Fatal(err)
	}
	e.Payload[5] ^= 1
	tampered, _ := json.Marshal(e)
	for _, data := range [][]byte{raw, tampered, []byte("null")} {
		if _, err := Verify(data, public); err == nil {
			t.Fatal("accepted unsigned or tampered catalog")
		}
	}
	if _, err := Verify(signed, ""); err == nil {
		t.Fatal("invalid public key")
	}
	for _, bad := range []string{"purpose", "version", "standard", "path", "hash", "size", "missing"} {
		var clone Index
		if err := json.Unmarshal(raw, &clone); err != nil {
			t.Fatal(err)
		}
		const p = "win32/x64/offline"
		f := clone.Files[p]
		switch bad {
		case "purpose":
			clone.Purpose = "helper-update"
		case "version":
			clone.Version = "v0.3.6"
		case "standard":
			f = clone.Files["win32/x64/msix"]
		case "path":
			f.Name = "../" + f.Name
		case "hash":
			f.SHA256 = strings.Repeat("z", 64)
		case "size":
			f.Size = 0
		case "missing":
			delete(clone.Files, "darwin/x64/offline")
		}
		clone.Files[p] = f
		data, _ := json.Marshal(clone)
		if _, err := Sign(data, key); err == nil {
			t.Fatal("signed", bad)
		}
		untrusted, _ := json.Marshal(envelope{Payload: data, Signature: ed25519.Sign(key, data)})
		if _, err := Verify(untrusted, public); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
