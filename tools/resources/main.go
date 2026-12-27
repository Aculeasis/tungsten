// Command resources generates the shared artwork and versioned manifests
// used by build.ps1. It uses no external Go modules beyond the project.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tungsten/internal/instance"
	"tungsten/internal/model"
	"tungsten/internal/release"
	"tungsten/internal/tray"
)

var versionPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:\.(\d+))?(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

func versionParts(version string) ([4]uint64, error) {
	var out [4]uint64
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return out, errors.New("invalid model version")
	}
	for i := range out {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.ParseUint(m[i+1], 10, 16)
		if err != nil {
			return out, errors.New("version components must fit in 16 bits")
		}
		out[i] = n
	}
	return out, nil
}

func makeICO() ([]byte, error) {
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 96, 128, 256}
	var frames [][]byte
	for _, size := range sizes {
		pixels := tray.IconPixels(size)
		img := image.NewRGBA(image.Rect(0, 0, size, size))
		for i := 0; i < len(pixels); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pixels[i+2], pixels[i+1], pixels[i], pixels[i+3]
		}
		var frame bytes.Buffer
		if err := png.Encode(&frame, img); err != nil {
			return nil, err
		}
		frames = append(frames, frame.Bytes())
	}
	var out bytes.Buffer
	write := func(v any) { _ = binary.Write(&out, binary.LittleEndian, v) }
	write(uint16(0))
	write(uint16(1))
	write(uint16(len(sizes)))
	offset := uint32(6 + 16*len(sizes))
	for i, size := range sizes {
		dimension := byte(size % 256)
		out.WriteByte(dimension)
		out.WriteByte(dimension)
		out.WriteByte(0)
		out.WriteByte(0)
		write(uint16(1))
		write(uint16(32))
		write(uint32(len(frames[i])))
		write(offset)
		offset += uint32(len(frames[i]))
	}
	for _, frame := range frames {
		out.Write(frame)
	}
	return out.Bytes(), nil
}

func generate(outDir, templatePath, version string) error {
	v, err := versionParts(version)
	if err != nil {
		return err
	}
	template, err := os.ReadFile(templatePath)
	if err != nil {
		return err
	}
	if !bytes.Contains(template, []byte("{{NAME}}")) || !bytes.Contains(template, []byte("{{VERSION}}")) {
		return errors.New("invalid manifest template")
	}
	ico, err := makeICO()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(outDir, 0700); err != nil {
		return err
	}
	if semver, err := release.Parse(version); err == nil {
		v[3] = uint64(semver[3])
	}
	numeric := fmt.Sprintf("%d.%d.%d.%d", v[0], v[1], v[2], v[3])
	header := fmt.Sprintf("#define TUNGSTEN_VERSION_NUM %d,%d,%d,%d\n#define TUNGSTEN_VERSION_TEXT \"%s\"\n", v[0], v[1], v[2], v[3], version)
	header += fmt.Sprintf("#define TUNGSTEN_PRODUCT %q\n#define TUNGSTEN_SERVICE_NAME %q\n#define TUNGSTEN_HELPER_NAME %q\n",
		instance.Name, instance.ServiceDir, instance.Name+" Maintenance")
	files := map[string][]byte{"tungsten.ico": ico, "version.h": []byte(header)}
	for _, target := range []struct{ file, name string }{{"client.manifest", "Client"}, {"service.manifest", "Service"}, {"maintenance.manifest", "Maintenance"}} {
		manifest := strings.ReplaceAll(string(template), "{{NAME}}", instance.ID+"."+target.name)
		manifest = strings.ReplaceAll(manifest, "{{VERSION}}", numeric)
		files[target.file] = []byte(manifest)
	}
	for name, data := range files {
		if err = os.WriteFile(filepath.Join(outDir, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	out := flag.String("out", "", "output directory")
	manifest := flag.String("manifest", "tools/resources/app.manifest", "manifest template")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "-out is required")
		os.Exit(2)
	}
	if err := generate(*out, *manifest, model.Version); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
