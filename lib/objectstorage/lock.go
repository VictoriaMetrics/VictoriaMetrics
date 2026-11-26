package objectstorage

import (
	"bytes"
	"path"
	"sort"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

const lockDirname = "lock"

// MustCreateLockFile makes sure fs is used exclusively by the instance with the given instanceID.
func MustCreateLockFile(fs FS, instanceID string) {
	instanceIDs := mustListLockInstanceIDs(fs)
	if len(instanceIDs) == 0 {
		lockFile := path.Join(lockDirname, instanceID)
		if err := fs.WriteFile(lockFile, bytes.NewReader(nil)); err != nil {
			logger.Panicf("FATAL: cannot create lock file at %q: %s", fs.GetPath(lockFile), err)
		}
		// List the lock files again, since another instance could create its lock file concurrently.
		instanceIDs = mustListLockInstanceIDs(fs)
	}
	if len(instanceIDs) != 1 || instanceIDs[0] != instanceID {
		logger.Panicf("FATAL: %q is locked by instance with id %q, while the current instance id is %q; "+
			"make sure a single process has exclusive access to %q; remove the lock files at %q if these instances no longer use it",
			fs.GetPath(""), instanceIDs, instanceID, fs.GetPath(""), fs.GetPath(lockDirname))
	}
}

func mustListLockInstanceIDs(fs FS) []string {
	files, err := fs.ListFilesRecursive(lockDirname)
	if err != nil {
		logger.Panicf("FATAL: cannot list lock files at %q: %s", fs.GetPath(lockDirname), err)
	}
	instanceIDs := make([]string, 0, len(files))
	for name := range files {
		instanceIDs = append(instanceIDs, name)
	}
	sort.Strings(instanceIDs)
	return instanceIDs
}
