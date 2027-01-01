package updater

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// PruneSetups keeps the running setup and the newest available rollback.
// Never follow an updates directory link or remove an entire directory.
func PruneSetups(data, running string) {
	current, ok := semanticVersion(running)
	if !ok || data == "" {
		return
	}
	failed := func(step string, err error) {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("operation=setup_cleanup step=%s permission=%t type=%T", step, errors.Is(err, os.ErrPermission), err)
		}
	}
	dir := filepath.Join(data, "updates")
	info, err := os.Lstat(dir)
	if err != nil {
		failed("stat", err)
		return
	}
	if !info.IsDir() {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		failed("open", err)
		return
	}
	defer root.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		failed("list", err)
		return
	}
	var previous [3]int
	keep := ""
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		v, ok := semanticVersion(name)
		if !ok || !entry.IsDir() || name != fmt.Sprintf("v%d.%d.%d", v[0], v[1], v[2]) || compareVersion(v, current) >= 0 {
			continue
		}
		path := filepath.Join(name, setupName)
		info, err := root.Lstat(path)
		if err != nil {
			failed("inspect", err)
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if keep == "" || compareVersion(v, previous) > 0 {
			path, keep = keep, path
			previous = v
		}
		if path != "" {
			if err := root.Remove(path); err != nil {
				failed("remove", err)
			} else {
				removed++
			}
		}
	}
	if removed > 0 {
		log.Printf("operation=setup_cleanup removed=%d", removed)
	}
}
