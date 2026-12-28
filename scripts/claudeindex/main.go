// Sign a complete, validated installer catalog, or check a downloaded one.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"aibj.cc/tools/aibj-connect/internal/claudemirror"
	"aibj.cc/tools/aibj-connect/internal/updatekey"
)

func main() {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 65537))
	if err != nil || len(raw) > 65536 || len(os.Args) != 2 {
		log.Fatal("expected sign or verify and a small index on stdin")
	}
	switch os.Args[1] {
	case "verify":
		index, err := claudemirror.Verify(raw, updatekey.Public)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(index.Version)
	case "sign":
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("AIBJ_UPDATE_SIGNING_KEY")))
		if err != nil || len(seed) != ed25519.SeedSize {
			log.Fatal("invalid signing key")
		}
		key := ed25519.NewKeyFromSeed(seed)
		if base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != updatekey.Public {
			log.Fatal("unexpected signing key")
		}
		signed, err := claudemirror.Sign(raw, key)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(string(signed))
	default:
		log.Fatal("expected sign or verify")
	}
}
