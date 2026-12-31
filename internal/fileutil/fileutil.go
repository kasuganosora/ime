package fileutil

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// WriteAtomic writes data to path via a sibling temp file and atomic rename.
// Parent directories are created with dirPerm when non-zero (default 0o755).
// When syncFile is true, the temp file is fsynced before closing.
func WriteAtomic(path string, data []byte, filePerm os.FileMode, dirPerm os.FileMode, syncFile bool) error {
	dir := filepath.Dir(path)
	if dirPerm == 0 {
		dirPerm = 0o755
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if syncFile {
		if err := tmp.Sync(); err != nil {
			cleanup()
			return err
		}
	}
	if err := tmp.Chmod(filePerm); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// ReadFileLimited reads a regular file whose size is within [minSize, maxSize].
func ReadFileLimited(path string, minSize, maxSize int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", path)
	}
	if st.Size() < minSize || st.Size() > maxSize {
		return nil, fmt.Errorf("%s: file size %d outside [%d,%d]", path, st.Size(), minSize, maxSize)
	}
	b := make([]byte, int(st.Size()))
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, err
	}
	return b, nil
}
