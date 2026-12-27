// Command updateindex writes the signed latest.json that AIBJ Connect reads to
// update itself. The signing seed comes from AIBJ_UPDATE_SIGNING_KEY (base64).
//
//	go run ./scripts/updateindex -version v0.3.2 -notes notes.txt -dir dist/v0.3.2 > latest.json
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"aibj.cc/tools/aibj-connect/internal/updatekey"
)

func main() {
	version := flag.String("version", "", "release tag such as v0.3.2")
	notes := flag.String("notes", "", "file whose first paragraph becomes the update notes")
	dir := flag.String("dir", "", "directory with the release ZIPs")
	flag.Parse()
	if err := run(*version, *notes, *dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(version, notesFile, dir string) error {
	if !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) || dir == "" {
		return fmt.Errorf("usage: updateindex -version vX.Y.Z -dir DIR [-notes FILE]")
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("AIBJ_UPDATE_SIGNING_KEY")))
	if err != nil || len(seed) != ed25519.SeedSize {
		return fmt.Errorf("AIBJ_UPDATE_SIGNING_KEY must be a base64 Ed25519 seed")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != updatekey.Public {
		return fmt.Errorf("signing key does not match internal/updatekey")
	}
	index := map[string]any{"version": version, "notes": "", "files": map[string]string{}, "sha256": map[string]string{}}
	if notesFile != "" {
		b, err := os.ReadFile(notesFile)
		if err != nil {
			return err
		}
		index["notes"] = summary(string(b))
	}
	for _, goos := range []string{"darwin", "windows"} {
		name := "aibj-connect-" + goos + ".zip"
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		index["files"].(map[string]string)[goos] = name
		index["sha256"].(map[string]string)[goos] = hex.EncodeToString(sum[:])
	}
	payload, err := json.Marshal(index)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(map[string]string{
		"payload":   base64.StdEncoding.EncodeToString(payload),
		"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload)),
	}, "", "  ")
	if err != nil {
		return err
	}
	os.Stdout.Write(append(out, '\n'))
	return nil
}

// summary keeps the first paragraph after the title of a release note.
func summary(s string) string {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || (line == "" && len(lines) == 0) {
			continue
		}
		if line == "" {
			break
		}
		lines = append(lines, line)
	}
	return string(bytes.TrimSpace([]byte(strings.Join(lines, " "))))
}
