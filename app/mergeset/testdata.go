package main

import (
	"crypto/rand"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

func GenerateItems1(tr storage.TimeRange, itemSizeBytes, itemsPerDay int) <-chan [][]byte {
	minDate, maxDate := tr.DateRange()
	numDays := int(maxDate - minDate + 1)
	itemsTotal := numDays * itemsPerDay
	return generateItems(minDate, maxDate, itemSizeBytes, itemsPerDay, itemsTotal, items1)
}

func GenerateItems2(tr storage.TimeRange, itemSizeBytes, itemsPerDay int) <-chan [][]byte {
	minDate, maxDate := tr.DateRange()
	numDays := int(maxDate - minDate + 1)
	itemsTotal := numDays * itemsPerDay * 10
	return generateItems(minDate, maxDate, itemSizeBytes, itemsPerDay, itemsTotal, items2)
}

func generateItems(minDate, maxDate uint64, itemSizeBytes, itemsPerDay, itemsTotal int, items func(itemSizeBytes int, date uint64) [][]byte) <-chan [][]byte {
	out := make(chan [][]byte)
	go func() {
		defer close(out)
		tt := time.NewTicker(1 * time.Second)
		defer tt.Stop()
		itemsGenerated := 0
		for date := minDate; date <= maxDate; date++ {
			for range itemsPerDay {
				ii := items(itemSizeBytes, date)
				out <- ii
				itemsGenerated += len(ii)
				select {
				case <-tt.C:
					p := float64(itemsGenerated) / float64(itemsTotal) * 100
					logger.Infof("generated %.2f%% items", p)
				default:
				}
			}
		}
	}()
	return out
}

func items1(itemSizeBytes int, date uint64) [][]byte {
	return [][]byte{item1(itemSizeBytes, date)}
}

func item1(itemSizeBytes int, date uint64) []byte {
	item := make([]byte, itemSizeBytes)
	dst := item[0:8]
	dst = dst[:0]
	_ = encoding.MarshalUint64(dst, date)
	_, _ = rand.Read(item[8:])
	return item
}

func dropItem1(tr storage.TimeRange, item []byte) bool {
	if len(item) < 8 {
		return false
	}
	date := encoding.UnmarshalUint64(item[0:8])
	minDate, maxDate := tr.DateRange()
	if maxDate < minDate {
		return false
	}
	return minDate <= date && date <= maxDate
}

const (
	// Global index entry types.
	nsPrefixMetricNameToTSID     = 0
	nsPrefixTagToMetricIDs       = 1
	nsPrefixMetricIDToTSID       = 2
	nsPrefixMetricIDToMetricName = 3
	nsPrefixDeletedMetricID      = 4

	// Per-day index entry types.
	nsPrefixDateToMetricID           = 5
	nsPrefixDateTagToMetricIDs       = 6
	nsPrefixDateMetricNameToTSID     = 7
	nsPrefixDateMetricIDToTSID       = 8
	nsPrefixDateMetricIDToMetricName = 9
)

var nsPrefixes = func() []byte {
	var p []byte
	p = append(p, nsPrefixMetricNameToTSID)
	p = append(p, nsPrefixTagToMetricIDs)
	p = append(p, nsPrefixMetricIDToTSID)
	p = append(p, nsPrefixMetricIDToMetricName)
	p = append(p, nsPrefixDeletedMetricID)
	p = append(p, nsPrefixDateToMetricID)
	p = append(p, nsPrefixDateTagToMetricIDs)
	p = append(p, nsPrefixDateMetricNameToTSID)
	p = append(p, nsPrefixDateMetricIDToTSID)
	p = append(p, nsPrefixDateMetricIDToMetricName)
	return p
}()

func items2(itemSizeBytes int, date uint64) [][]byte {
	items := make([][]byte, len(nsPrefixes))
	for i, prefix := range nsPrefixes {
		items[i] = item2(itemSizeBytes, prefix, date)
	}
	return items
}

func item2(itemSizeBytes int, prefix byte, date uint64) []byte {
	item := make([]byte, itemSizeBytes)
	item[0] = prefix
	dst := item[1:9]
	dst = dst[:0]
	_ = encoding.MarshalUint64(dst, date)
	_, _ = rand.Read(item[9:])
	return item
}

func dropItem2(tr storage.TimeRange, item []byte) bool {
	if len(item) < 9 {
		return false
	}

	prefix := item[0]
	if prefix < nsPrefixDateToMetricID || prefix > nsPrefixDateMetricIDToMetricName {
		return false
	}

	date := encoding.UnmarshalUint64(item[1:9])
	minDate, maxDate := tr.DateRange()
	if maxDate < minDate {
		return false
	}
	return minDate <= date && date <= maxDate
}
