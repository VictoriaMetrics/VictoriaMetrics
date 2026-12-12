package promutil

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func BenchmarkLabelsCompressorCompress(b *testing.B) {
	var lc LabelsCompressor
	series := newTestSeries(100, 10)

	b.ReportAllocs()
	b.SetBytes(int64(len(series)))

	b.RunParallel(func(pb *testing.PB) {
		var dst []byte
		for pb.Next() {
			dst = dst[:0]
			for _, labels := range series {
				dst = lc.Compress(dst, labels)
			}
			Sink.Add(uint64(len(dst)))
		}
	})
}

func BenchmarkLabelsCompressorDecompress(b *testing.B) {
	var lc LabelsCompressor
	series := newTestSeries(100, 10)
	datas := make([][]byte, len(series))
	var dst []byte
	for i, labels := range series {
		dstLen := len(dst)
		dst = lc.Compress(dst, labels)
		datas[i] = dst[dstLen:]
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(series)))

	b.RunParallel(func(pb *testing.PB) {
		var labels []prompb.Label
		for pb.Next() {
			for _, data := range datas {
				labels = lc.Decompress(labels[:0], data)
			}
			Sink.Add(uint64(len(labels)))
		}
	})
}

func BenchmarkLabelsCompressorCompressAfterRotateGen(b *testing.B) {
	// Measures Compress for labels from the previous generation, which are moved to the current generation.
	var lc LabelsCompressor
	series := newTestSeries(100, 10)
	var dst []byte
	for _, labels := range series {
		dst = lc.Compress(dst[:0], labels)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(series)))

	for b.Loop() {
		lc.RotateGen()
		dst = dst[:0]
		for _, labels := range series {
			dst = lc.Compress(dst, labels)
		}
		Sink.Add(uint64(len(dst)))
	}
}

func BenchmarkLabelsCompressorChurn(b *testing.B) {
	// Measures Compress for new labels, which re-use idxs freed by RotateGen.
	var lc LabelsCompressor
	const seriesPerGeneration = 1000
	labels := []prompb.Label{
		{Name: "job", Value: "stable"},
		{Name: "pod", Value: ""},
	}
	var dst []byte

	b.ReportAllocs()
	b.SetBytes(seriesPerGeneration)

	gen := 0
	for b.Loop() {
		for i := range seriesPerGeneration {
			labels[1].Value = fmt.Sprintf("pod-%d-%d", gen, i)
			dst = lc.Compress(dst[:0], labels)
		}
		lc.RotateGen()
		gen++
	}
	Sink.Add(uint64(len(dst)))
}

var Sink atomic.Uint64
