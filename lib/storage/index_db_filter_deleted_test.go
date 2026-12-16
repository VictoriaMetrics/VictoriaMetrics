package storage

import (
	"bytes"
	"reflect"
	"sort"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/mergeset"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/uint64set"
)

func TestFilterDeletedMetricIDs(t *testing.T) {
	const date = 1234567901233

	tagRow := func(nsPrefix byte, key, value string, metricIDs ...uint64) string {
		dst := marshalCommonPrefix(nil, nsPrefix)
		if nsPrefix == nsPrefixDateTagToMetricIDs {
			dst = encoding.MarshalUint64(dst, date)
		}
		tag := &Tag{
			Key:   []byte(key),
			Value: []byte(value),
		}
		dst = tag.Marshal(dst)
		for _, metricID := range metricIDs {
			dst = encoding.MarshalUint64(dst, metricID)
		}
		return string(dst)
	}
	x := func(key, value string, metricIDs ...uint64) string {
		return tagRow(nsPrefixTagToMetricIDs, key, value, metricIDs...)
	}
	y := func(key, value string, metricIDs ...uint64) string {
		return tagRow(nsPrefixDateTagToMetricIDs, key, value, metricIDs...)
	}
	metricIDToMetricName := func(metricID uint64, name string) string {
		dst := marshalCommonPrefix(nil, nsPrefixMetricIDToMetricName)
		dst = encoding.MarshalUint64(dst, metricID)
		dst = append(dst, name...)
		return string(dst)
	}
	dateToMetricID := func(date, metricID uint64) string {
		dst := marshalCommonPrefix(nil, nsPrefixDateToMetricID)
		dst = encoding.MarshalUint64(dst, date)
		dst = encoding.MarshalUint64(dst, metricID)
		return string(dst)
	}
	metricNameToTSID := func(name string, metricID uint64) string {
		dst := marshalCommonPrefix(nil, nsPrefixMetricNameToTSID)
		dst = append(dst, name...)
		dst = append(dst, kvSeparatorChar)
		tsid := &TSID{MetricID: metricID}
		dst = tsid.Marshal(dst)
		return string(dst)
	}
	dateMetricNameToTSID := func(date uint64, name string, metricID uint64) string {
		dst := marshalCommonPrefix(nil, nsPrefixDateMetricNameToTSID)
		dst = encoding.MarshalUint64(dst, date)
		dst = append(dst, name...)
		dst = append(dst, kvSeparatorChar)
		tsid := &TSID{MetricID: metricID}
		dst = tsid.Marshal(dst)
		return string(dst)
	}
	dateMetricIDToMetricName := func(date, metricID uint64, name string) string {
		dst := marshalCommonPrefix(nil, nsPrefixDateMetricIDToMetricName)
		dst = encoding.MarshalUint64(dst, date)
		dst = encoding.MarshalUint64(dst, metricID)
		dst = append(dst, name...)
		return string(dst)
	}
	deletedMetricIDRow := func(metricID uint64) string {
		dst := marshalCommonPrefix(nil, nsPrefixDeletedMetricID)
		dst = encoding.MarshalUint64(dst, metricID)
		return string(dst)
	}

	// f verifies that filterDeletedMetricIDs(rows, deleted) returns expected rows.
	// rows must be sorted. If sameBlock is set, the original data and items
	// must be returned as is.
	f := func(rows []string, deleted []uint64, expected []string, sameBlock bool) {
		t.Helper()

		if !sort.StringsAreSorted(rows) {
			t.Fatalf("BUG: source rows must be sorted")
		}
		var data []byte
		var items []mergeset.Item
		for _, row := range rows {
			start := uint32(len(data))
			data = append(data, row...)
			items = append(items, mergeset.Item{
				Start: start,
				End:   uint32(len(data)),
			})
		}
		dmis := &uint64set.Set{}
		dmis.AddMulti(deleted)

		resultData, resultItems := filterDeletedMetricIDs(data, items, dmis)

		var result []string
		for _, it := range resultItems {
			result = append(result, string(it.Bytes(resultData)))
		}
		if !reflect.DeepEqual(result, expected) {
			t.Fatalf("unexpected rows\ngot\n%X\nwant\n%X", result, expected)
		}
		if !checkItemsSorted(resultData, resultItems) {
			t.Fatalf("result rows aren't sorted: %X", result)
		}

		// The resultData must consist of the result rows only and must be contiguous.
		var wantData []byte
		for _, row := range expected {
			wantData = append(wantData, row...)
		}
		if !bytes.Equal(resultData, wantData) {
			t.Fatalf("unexpected resultData\ngot\n%X\nwant\n%X", resultData, wantData)
		}

		// The first and the last rows must satisfy the mergeset requirements.
		if len(result) > 0 {
			if result[0] < rows[0] {
				t.Fatalf("the first row must be >= the original first row\ngot\n%X\nwant\n%X", result[0], rows[0])
			}
			if result[len(result)-1] > rows[len(rows)-1] {
				t.Fatalf("the last row must be <= the original last row\ngot\n%X\nwant\n%X", result[len(result)-1], rows[len(rows)-1])
			}
		}

		if sameBlock && len(data) > 0 && &resultData[0] != &data[0] {
			t.Fatalf("the original data must be returned when nothing is deleted")
		}
	}

	// Nothing to filter
	f(nil, nil, nil, false)
	f([]string{x("a", "1", 1)}, []uint64{1}, []string{x("a", "1", 1)}, true)
	f([]string{x("a", "1", 1), x("b", "1", 1)}, []uint64{1}, []string{x("a", "1", 1), x("b", "1", 1)}, true)

	// No deleted metricIDs
	rows := []string{x("a", "1", 100), x("k", "v", 5, 7, 9), metricIDToMetricName(7, "foo"), x("z", "1", 100)}
	sort.Strings(rows)
	f(rows, nil, rows, true)

	// Deleted metricIDs aren't present in the block
	f(rows, []uint64{1, 2, 3}, rows, true)

	// Partial deletion in a tag row
	f(
		[]string{x("a", "1", 100), x("k", "v", 5, 7, 9), x("z", "1", 100)},
		[]uint64{7},
		[]string{x("a", "1", 100), x("k", "v", 5, 9), x("z", "1", 100)},
		false,
	)
	f(
		[]string{y("a", "1", 100), y("k", "v", 5, 7, 9), y("z", "1", 100)},
		[]uint64{7},
		[]string{y("a", "1", 100), y("k", "v", 5, 9), y("z", "1", 100)},
		false,
	)

	// All the metricIDs in a tag row are deleted
	f(
		[]string{x("a", "1", 100), x("k", "v", 5, 7), x("l", "v", 8), x("z", "1", 100)},
		[]uint64{5, 7},
		[]string{x("a", "1", 100), x("l", "v", 8), x("z", "1", 100)},
		false,
	)

	// The first and the last rows are always kept as is, even if they contain deleted metricIDs.
	f(
		[]string{x("a", "1", 1), x("k", "v", 1, 2), x("z", "1", 1)},
		[]uint64{1},
		[]string{x("a", "1", 1), x("k", "v", 2), x("z", "1", 1)},
		false,
	)
	f(
		[]string{x("a", "1", 1), x("z", "1", 1)},
		[]uint64{1},
		[]string{x("a", "1", 1), x("z", "1", 1)},
		true,
	)

	// Deleting the first metricID in a row changes the row key, so the rows must be re-sorted.
	f(
		[]string{x("a", "1", 100), x("k", "v", 1, 9), x("k", "v", 5), x("z", "1", 100)},
		[]uint64{1},
		[]string{x("a", "1", 100), x("k", "v", 5), x("k", "v", 9), x("z", "1", 100)},
		false,
	)

	// The row is kept as is if the repacked row would go out of the block boundaries.
	f(
		[]string{x("k", "v", 1), x("k", "v", 2, 100), x("k", "v", 50)},
		[]uint64{2},
		[]string{x("k", "v", 1), x("k", "v", 2, 100), x("k", "v", 50)},
		true,
	)

	// Rows other than tag rows.
	rows = []string{
		metricNameToTSID("a", 100),
		metricNameToTSID("b", 7),
		metricNameToTSID("c", 8),
		metricIDToMetricName(7, "foo"),
		metricIDToMetricName(8, "bar"),
		dateToMetricID(date, 7),
		dateToMetricID(date, 8),
		dateMetricNameToTSID(date, "x", 7),
		dateMetricNameToTSID(date, "y", 8),
		dateMetricNameToTSID(date, "z", 100),
		dateMetricIDToMetricName(date, 7, "foo"),
		dateMetricIDToMetricName(date, 8, "bar"),
		dateMetricIDToMetricName(date, 100, "baz"),
	}
	f(
		rows,
		[]uint64{7},
		[]string{
			metricNameToTSID("a", 100),
			metricNameToTSID("c", 8),
			metricIDToMetricName(8, "bar"),
			dateToMetricID(date, 8),
			dateMetricNameToTSID(date, "y", 8),
			dateMetricNameToTSID(date, "z", 100),
			dateMetricIDToMetricName(date, 8, "bar"),
			dateMetricIDToMetricName(date, 100, "baz"),
		},
		false,
	)

	// Rows with prefixes that aren't handled (MetricIDToTSID, DeletedMetricID) must be kept
	// as is, even if they refer to deleted metricIDs. The tag row with the deleted metricID
	// and the MetricIDToMetricName row are removed.
	rows = []string{
		metricNameToTSID("a", 100),
		x("k", "v", 7),
		string(append(marshalCommonPrefix(nil, nsPrefixMetricIDToTSID), encoding.MarshalUint64(nil, 7)...)),
		metricIDToMetricName(7, "foo"),
		deletedMetricIDRow(7),
		deletedMetricIDRow(8),
		dateMetricNameToTSID(date, "z", 100),
	}
	f(
		rows,
		[]uint64{7},
		[]string{
			metricNameToTSID("a", 100),
			string(append(marshalCommonPrefix(nil, nsPrefixMetricIDToTSID), encoding.MarshalUint64(nil, 7)...)),
			deletedMetricIDRow(7),
			deletedMetricIDRow(8),
			dateMetricNameToTSID(date, "z", 100),
		},
		false,
	)
	// Malformed rows must be kept as is.
	short := func(nsPrefix byte, n int) string {
		return string(append([]byte{nsPrefix}, bytes.Repeat([]byte{7}, n)...))
	}
	rows = []string{
		metricNameToTSID("a", 100),
		short(nsPrefixTagToMetricIDs, 3),
		short(nsPrefixMetricIDToMetricName, 3),
		short(nsPrefixDateToMetricID, 10),
		short(nsPrefixDateMetricNameToTSID, 3),
		short(nsPrefixDateMetricIDToMetricName, 10),
		"\xff",
	}
	f(rows, []uint64{7, 0x0707070707070707}, rows, true)
}
