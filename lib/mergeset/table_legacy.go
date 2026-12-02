package mergeset

import (
	"context"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// LegacyCreateSnapshotAt creates a snapshot of a legacy IndexDB in dstDir.
func (tb *Table) LegacyCreateSnapshotAt(ctx context.Context, dstDir string) error {
	logger.Infof("creating legacy IndexDB snapshot of %q...", tb.path)
	startTime := time.Now()
	if err := tb.CreateSnapshotAt(ctx, dstDir); err != nil {
		logger.Errorf("creating legacy IndexDB snapshot of %q at %q failed after %.3f seconds:: %s",
			tb.path, dstDir, time.Since(startTime).Seconds(), err)
		return err
	}
	logger.Infof("created legacy IndexDB snapshot of %q at %q in %.3f seconds", tb.path, dstDir, time.Since(startTime).Seconds())
	return nil
}
