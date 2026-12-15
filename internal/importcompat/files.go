package importcompat

import (
	"os"
	"sort"
)

func osReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func readDirSorted(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}
