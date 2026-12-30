//go:build windows

package imecore

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const (
	// fileFlagRandomAccess (Win32 FILE_FLAG_RANDOM_ACCESS) hints to the Windows
	// Cache Manager / Memory Manager that accesses are random, matching Unix MADV_RANDOM.
	fileFlagRandomAccess  = 0x10000000
	errFilenameExcedRange = syscall.Errno(206) // Win32 ERROR_FILENAME_EXCED_RANGE
)

func openReadOnlyWin32(path string) (syscall.Handle, error) {
	if path == "" {
		return syscall.InvalidHandle, &os.PathError{Op: "open", Path: path, Err: syscall.ERROR_FILE_NOT_FOUND}
	}
	for i := 0; i < len(path); i++ {
		if path[i] == 0 {
			return syscall.InvalidHandle, &os.PathError{Op: "open", Path: path, Err: syscall.EINVAL}
		}
	}

	const shareMode = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE

	// Zero-allocation stack UTF-16 encoding fast path for standard-length paths.
	if len(path) < 240 {
		var buf [260]uint16
		n := 0
		fits := true
		for i := 0; i < len(path); {
			c := path[i]
			if c < utf8.RuneSelf {
				if n+1 >= len(buf) {
					fits = false
					break
				}
				buf[n] = uint16(c)
				n++
				i++
				continue
			}
			r, w := utf8.DecodeRuneInString(path[i:])
			i += w
			if r <= 0xFFFF {
				if n+1 >= len(buf) {
					fits = false
					break
				}
				buf[n] = uint16(r)
				n++
			} else {
				if n+2 >= len(buf) {
					fits = false
					break
				}
				r1, r2 := utf16.EncodeRune(r)
				buf[n] = uint16(r1)
				buf[n+1] = uint16(r2)
				n += 2
			}
		}
		if fits {
			buf[n] = 0
			fd, err := syscall.CreateFile(
				&buf[0],
				syscall.GENERIC_READ,
				shareMode,
				nil,
				syscall.OPEN_EXISTING,
				fileFlagRandomAccess,
				0,
			)
			if err == nil {
				return fd, nil
			}
			// Relative paths inside a deep working directory may exceed MAX_PATH;
			// retry with extended-length \\?\ normalization when applicable.
			if err != errFilenameExcedRange && !(err == syscall.ERROR_PATH_NOT_FOUND && !filepath.IsAbs(path)) {
				return syscall.InvalidHandle, &os.PathError{Op: "open", Path: path, Err: err}
			}
		}
	}

	target := addExtendedPathPrefix(path)
	p, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return syscall.InvalidHandle, &os.PathError{Op: "open", Path: path, Err: err}
	}
	fd, err := syscall.CreateFile(
		p,
		syscall.GENERIC_READ,
		shareMode,
		nil,
		syscall.OPEN_EXISTING,
		fileFlagRandomAccess,
		0,
	)
	if err != nil {
		return syscall.InvalidHandle, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return fd, nil
}

func addExtendedPathPrefix(path string) string {
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\??\`) || strings.HasPrefix(path, `\\.\`) {
		return path
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	if len(abs) < 248 {
		return abs
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:]
	}
	return `\\?\` + abs
}

func mmapReadOnly(path string) (data []byte, mapped bool, err error) {
	fd, err := openReadOnlyWin32(path)
	if err != nil {
		return nil, false, err
	}

	var fi syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(fd, &fi); err != nil {
		_ = syscall.CloseHandle(fd)
		return nil, false, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if fi.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = syscall.CloseHandle(fd)
		return nil, false, fmt.Errorf("mmap: %s is a directory", path)
	}
	sz := int64(fi.FileSizeHigh)<<32 | int64(fi.FileSizeLow)
	if sz <= 0 {
		_ = syscall.CloseHandle(fd)
		return nil, false, nil
	}
	if sz > math.MaxInt {
		_ = syscall.CloseHandle(fd)
		return nil, false, fmt.Errorf("mmap: file %s too large (%d bytes)", path, sz)
	}

	h, err := syscall.CreateFileMapping(
		fd,
		nil,
		syscall.PAGE_READONLY,
		0,
		0,
		nil,
	)
	_ = syscall.CloseHandle(fd)
	if err != nil {
		return nil, false, err
	}

	addr, err := syscall.MapViewOfFile(
		h,
		syscall.FILE_MAP_READ,
		0,
		0,
		uintptr(sz),
	)
	if err != nil {
		_ = syscall.CloseHandle(h)
		return nil, false, err
	}
	if addr == 0 {
		_ = syscall.CloseHandle(h)
		return nil, false, fmt.Errorf("mmap: MapViewOfFile(%s) returned nil view", path)
	}

	// Mapped views hold an internal kernel reference to the section object, so
	// closing both the file handle and the mapping handle immediately leaves
	// zero open Win32 handles while mapped. When munmapReadOnly calls
	// UnmapViewOfFile, Windows drops the final reference immediately so the
	// underlying file can be updated, renamed, or deleted cleanly.
	if err := syscall.CloseHandle(h); err != nil {
		_ = syscall.UnmapViewOfFile(addr)
		return nil, false, err
	}

	b := unsafe.Slice((*byte)(unsafe.Add(nil, addr)), int(sz))
	return b, true, nil
}

func munmapReadOnly(data []byte, mapped bool) error {
	if !mapped || len(data) == 0 {
		return nil
	}
	return syscall.UnmapViewOfFile(uintptr(unsafe.Pointer(&data[0])))
}
