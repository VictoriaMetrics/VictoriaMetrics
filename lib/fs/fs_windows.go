package fs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs/fsutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"golang.org/x/sys/windows"
)

// at windows only files could be synced
// Sync for directories is not supported.
func mustSyncPath(_ string) {
}

const (
	lockfileExclusiveLock = 2
	fileFlagNormal        = 0x00000080
)

// https://github.com/juju/fslock/blob/master/fslock_windows.go
func createFlockFile(flockFile string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(flockFile)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		name,
		windows.GENERIC_READ|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_FLAG_OVERLAPPED|fileFlagNormal,
		0)
	if err != nil {
		return nil, fmt.Errorf("cannot create lock file %q: %w", flockFile, err)
	}
	ol, err := newOverlapped()
	if err != nil {
		return nil, fmt.Errorf("cannot create Overlapped handler: %w", err)
	}
	// https://docs.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-lockfileex
	err = windows.LockFileEx(handle, lockfileExclusiveLock, 0, 0, 0, ol)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), flockFile), nil
}

var (
	mmapByAddrLock sync.Mutex
	mmapByAddr     = map[uintptr]windows.Handle{}
)

func mmap(fd, length int) ([]byte, error) {
	flProtect := uint32(windows.PAGE_READONLY)
	dwDesiredAccess := uint32(windows.FILE_MAP_READ)
	// https://learn.microsoft.com/en-us/windows/win32/memory/creating-a-file-mapping-object#file-mapping-size
	// do not specify any length params, windows will set it according to the file size.
	// If length > file size, truncate is required according to api definition, we don't want it.
	h, errno := windows.CreateFileMapping(windows.Handle(fd), nil, flProtect, 0, 0, nil)
	if h == 0 {
		return nil, os.NewSyscallError("CreateFileMapping", errno)
	}
	addr, errno := windows.MapViewOfFile(h, dwDesiredAccess, 0, 0, 0)
	if addr == 0 {
		windows.CloseHandle(h)
		return nil, os.NewSyscallError("MapViewOfFile", errno)
	}

	// mitigate go vet false positive
	// https://github.com/golang/go/issues/58625
	addrPtr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	data := unsafe.Slice((*byte)(addrPtr), length)

	mmapByAddrLock.Lock()
	mmapByAddr[addr] = h
	mmapByAddrLock.Unlock()

	return data, nil
}

func mUnmap(data []byte) error {
	// flush is not needed, since we perform only reading operation.
	// In case of write, additional call FlushViewOfFile must be performed.
	addr := uintptr(unsafe.Pointer(unsafe.SliceData(data)))

	mmapByAddrLock.Lock()
	h, ok := mmapByAddr[addr]
	if !ok {
		logger.Panicf("BUG: unmapping for non exist addr: %d", addr)
	}
	delete(mmapByAddr, addr)
	mmapByAddrLock.Unlock()

	if err := windows.UnmapViewOfFile(addr); err != nil {
		return fmt.Errorf("cannot unmap memory mapped file: %w", err)
	}
	errno := windows.CloseHandle(h)
	return os.NewSyscallError("CloseHandle", errno)
}

func mustGetDiskSpace(path string) (total, free uint64) {
	// https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-getdiskfreespaceexw
	err := windows.GetDiskFreeSpaceEx(windows.StringToUTF16Ptr(path), &free, &total, nil)
	if err != nil {
		logger.Panicf("FATAL: cannot get free space for %q : %s", path, err)
	}
	return total, free
}

// stub
func fadviseSequentialRead(_ *os.File, _ bool) error {
	return nil
}

// stub
func fadviseRandomRead(_ *os.File) error {
	return nil
}

// stub
func madviseRandomRead(_ []byte) error {
	return nil
}

// https://docs.microsoft.com/en-us/windows/win32/api/minwinbase/ns-minwinbase-overlapped
func newOverlapped() (*windows.Overlapped, error) {
	event, err := windows.CreateEvent(nil, 1, 1, nil)
	if err != nil {
		return nil, fmt.Errorf("cannot create event: %w", err)
	}
	return &windows.Overlapped{HEvent: event}, nil
}

func getFsType(_ string) string {
	return "unknown"
}

var (
	kernel32DLL      = windows.NewLazySystemDLL("kernel32.dll")
	procReplaceFileW = kernel32DLL.NewProc("ReplaceFileW")
)

const (
	replaceFileIgnoreMergeErrors = 0x00000002
	replaceFileIgnoreACLErrors   = 0x00000004
)

func renameFile(src, dst string, canOverwrite bool) error {
	return renameFileWithFallback(src, dst, canOverwrite, os.Rename, replaceFile)
}

func renameFileWithFallback(
	src, dst string,
	canOverwrite bool,
	renameFn func(oldpath, newpath string) error,
	replaceFn func(dst, src string) error,
) error {
	err := renameFn(src, dst)
	if err == nil {
		return nil
	}
	// On Windows containers running with Process isolation and a Docker volume,
	// MoveFileEx(MOVEFILE_REPLACE_EXISTING) used by os.Rename may fail with
	// ERROR_PATH_NOT_FOUND ("The system cannot find the path specified.")
	// even when both the source file and destination directory exist.
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/10660
	if !errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return err
	}
	if _, statErr := os.Stat(src); statErr != nil {
		return err
	}
	if _, statErr := os.Stat(filepath.Dir(dst)); statErr != nil {
		return err
	}

	dstExists := false
	if _, statErr := os.Stat(dst); statErr == nil {
		dstExists = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return err
	}

	if dstExists {
		if !canOverwrite {
			return err
		}
		if replaceErr := replaceFn(dst, src); replaceErr == nil {
			return nil
		}
		if removeErr := os.Remove(dst); removeErr != nil {
			return fmt.Errorf("%w (cannot remove existing destination: %w)", err, removeErr)
		}
		if retryErr := renameFn(src, dst); retryErr == nil {
			return nil
		}
	}

	if copyErr := copyAndRemoveFile(src, dst); copyErr != nil {
		return fmt.Errorf("%w (fallback copy failed: %w)", err, copyErr)
	}
	return nil
}

func replaceFile(dst, src string) error {
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	r1, _, callErr := procReplaceFileW.Call(
		uintptr(unsafe.Pointer(dstPtr)),
		uintptr(unsafe.Pointer(srcPtr)),
		0,
		uintptr(replaceFileIgnoreMergeErrors|replaceFileIgnoreACLErrors),
		0,
		0,
	)
	if r1 == 0 {
		return callErr
	}
	return nil
}

func copyAndRemoveFile(src, dst string) error {
	srcF, err := os.Open(src)
	if err != nil {
		return err
	}
	dstF, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		_ = srcF.Close()
		return err
	}
	if _, err := io.Copy(dstF, srcF); err != nil {
		_ = dstF.Close()
		_ = srcF.Close()
		return err
	}
	if !fsutil.IsFsyncDisabled() {
		if err := dstF.Sync(); err != nil {
			_ = dstF.Close()
			_ = srcF.Close()
			return err
		}
	}
	if err := dstF.Close(); err != nil {
		_ = srcF.Close()
		return err
	}
	if err := srcF.Close(); err != nil {
		return err
	}
	return os.Remove(src)
}
