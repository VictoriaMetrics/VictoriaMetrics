//go:build !linux

package fslocal

// CanPreallocate is true if file preallocation is implemented for this OS.
const CanPreallocate = false

func preallocateFile(_ string, _ int64) error {
	return nil
}
