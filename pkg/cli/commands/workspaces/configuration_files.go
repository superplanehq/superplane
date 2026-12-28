package workspaces

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func readConfigurationReference(directory *os.Root, reference string) (string, error) {
	// Root confines reads even if a path changes after these symlink checks.
	parts := strings.Split(reference, "/")
	var expected os.FileInfo
	for index := range parts {
		info, err := directory.Lstat(strings.Join(parts[:index+1], "/"))
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symbolic links are not supported")
		}
		if index == len(parts)-1 {
			if !info.Mode().IsRegular() {
				return "", fmt.Errorf("the reference must be a regular file")
			}
			expected = info
		}
	}
	file, err := directory.Open(reference)
	if err != nil {
		return "", err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		return "", fmt.Errorf("the input changed while opening; use a regular file without symbolic links")
	}
	content, err := io.ReadAll(file)
	return string(content), err
}

// Walk from the filesystem root so selected directories cannot hide symlinks.
func openConfigurationInputDirectory(directory string) (*os.Root, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	rootPath := filepath.VolumeName(absolute) + string(filepath.Separator)
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(absolute, rootPath), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		info, err := root.Lstat(part)
		if err != nil {
			root.Close()
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, fmt.Errorf("%s must be a directory without symbolic links", part)
		}
		next, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}
