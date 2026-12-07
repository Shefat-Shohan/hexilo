// Command shoot renders a local folder (index.html and its files) in the
// browser skill image and saves a full-page screenshot. It makes the design
// images for the image-to-website samples:
//
//	go run ./engine/cmd/shoot -dir samples/designs/src/coffee -out samples/designs/coffee.png
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"hexilo/engine/skill"
	"hexilo/engine/swarm"
)

func main() {
	dir := flag.String("dir", "", "folder with index.html")
	out := flag.String("out", "shot.png", "screenshot file")
	width := flag.Int("width", 1280, "page width in px")
	checks := flag.Bool("axe", false, "run axe-core and print its findings")
	flag.Parse()
	if err := run(*dir, *out, *width, *checks); err != nil {
		fmt.Fprintln(os.Stderr, "shoot:", err)
		os.Exit(1)
	}
}

func run(dir, out string, width int, checks bool) error {
	site := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		site[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		return err
	}
	s := &swarm.Shooter{Docker: &skill.DockerRunner{Bin: "docker"}, Image: "swarm-skill-browser:dev", BuildDir: "skills/browser"}
	shot, err := s.Shoot(context.Background(), site, width, checks)
	if err != nil {
		return err
	}
	fmt.Printf("%s: %d px tall, sections %v, errors %v\n", out, shot.PageHeight, shot.Sections, shot.Errors)
	for _, f := range shot.Findings {
		fmt.Printf("  axe [%s] %s\n", f.Severity, f.Title)
	}
	return os.WriteFile(out, shot.PNG, 0o644)
}
