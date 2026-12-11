package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// secureRemoveTreeBestEffort removes a credential mount tree without stopping
// at the first hostile artifact. Regular files are zeroed when possible;
// symlinks are never followed and os.RemoveAll is still attempted at the end.
func secureRemoveTreeBestEffort(root string) error {
	if root == "" {
		return nil
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(root)
	}
	if !info.IsDir() {
		return os.Remove(root)
	}

	var problems []error
	if err := prepareMountDirForRemoval(root); err != nil {
		problems = append(problems, fmt.Errorf("restore mount dir permission: %w", err))
	}
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			problems = append(problems, walkErr)
			return nil
		}
		if entry.IsDir() {
			if err := prepareMountDirForRemoval(path); err != nil {
				problems = append(problems, fmt.Errorf("restore dir permission: %w", err))
			}
			return nil
		}
		if entry.Type().IsRegular() {
			if err := prepareMountFileForRemoval(path); err != nil {
				problems = append(problems, fmt.Errorf("restore file permission: %w", err))
			}
			if err := SecureDeleteFile(path); err != nil {
				problems = append(problems, fmt.Errorf("erase mounted file: %w", err))
			}
		}
		return nil
	})
	if walkErr != nil {
		problems = append(problems, walkErr)
	}
	if err := os.RemoveAll(root); err != nil {
		problems = append(problems, fmt.Errorf("remove mount tree: %w", err))
	}
	return errors.Join(problems...)
}
