// The build uses this host tool to create resources and verify the linked Windows launcher.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"

	"github.com/tc-hib/winres"
	"golang.org/x/image/draw"
)

const group = winres.ID(1) // The launcher loads MAKEINTRESOURCE(1).

func artwork(dir string) (*winres.Icon, error) {
	var frames []image.Image
	for _, size := range []int{16, 32, 48, 512} {
		path := filepath.Join(dir, fmt.Sprintf("icon-%d.png", size))
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		frame, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if frame.Bounds().Size() != image.Pt(size, size) {
			return nil, fmt.Errorf("%s: expected %dx%d pixels", path, size, size)
		}
		if size == 512 {
			scaled := image.NewNRGBA(image.Rect(0, 0, 256, 256))
			draw.CatmullRom.Scale(scaled, scaled.Bounds(), frame, frame.Bounds(), draw.Src, nil)
			frame = scaled
		}
		frames = append(frames, frame)
	}
	return winres.NewIconFromImages(frames)
}

func run(action, dir, path string) error {
	icon, err := artwork(dir)
	if err != nil {
		return err
	}
	switch action {
	case "generate":
		var resources winres.ResourceSet
		resources.SetManifest(winres.AppManifest{
			Description:    "AIBJ Codex Connect",
			ExecutionLevel: winres.AsInvoker,
		})
		if err := resources.SetIcon(group, icon); err != nil {
			return err
		}
		out, err := os.Create(path)
		if err != nil {
			return err
		}
		if err := resources.WriteObject(out, winres.ArchI386); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	case "verify":
		exe, err := os.Open(path)
		if err != nil {
			return err
		}
		defer exe.Close()
		resources, err := winres.LoadFromEXE(exe)
		if err != nil {
			return err
		}
		manifest, err := winres.AppManifestFromXML(resources.Get(winres.RT_MANIFEST, winres.ID(1), winres.LCIDDefault))
		if err != nil || manifest.ExecutionLevel != winres.AsInvoker || manifest.UIAccess || manifest.AutoElevate {
			return fmt.Errorf("%s: invalid user-level launcher manifest", path)
		}
		linked, err := resources.GetIcon(group)
		if err != nil {
			return err
		}
		var got, want bytes.Buffer
		if err := linked.SaveICO(&got); err != nil {
			return err
		}
		if err := icon.SaveICO(&want); err != nil {
			return err
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			return fmt.Errorf("%s: embedded icons differ from brand artwork", path)
		}
		return nil
	default:
		return fmt.Errorf("unknown action %q", action)
	}
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 4 {
		log.Fatal("usage: windows-icons generate|verify BRAND_DIR OUTPUT_FILE")
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		log.Fatal(err)
	}
}
