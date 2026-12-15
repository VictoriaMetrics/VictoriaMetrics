package actions

import (
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/backup/common"
)

func TestCheckPartsInsideDir(t *testing.T) {
	f := func(dir string, paths []string, wantErr bool) {
		t.Helper()
		parts := make([]common.Part, len(paths))
		for i, p := range paths {
			parts[i] = common.Part{Path: p}
		}
		err := checkPartsInsideDir(dir, parts)
		if (err != nil) != wantErr {
			t.Fatalf("checkPartsInsideDir(%q, %q): got err %v; wantErr %v", dir, paths, err, wantErr)
		}
	}

	f("/data/storage", []string{"data/file.bin", "indexdb/a/b"}, false)
	f("/data/storage", nil, false)
	f("/data/storage", []string{"data/file.bin", "../../etc/cron.d/x"}, true)
	f("/data/storage", []string{"src/data/../../../../home/user/escaped"}, true)
}
