package storage

import (
	"path/filepath"
	"sync"
	"unsafe"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/blockcache"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/filestream"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/memory"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/objectstorage"
)

var ibCache = blockcache.NewCache(getMaxIndexBlocksCacheSize)

func getMaxIndexBlocksCacheSize() int {
	maxIndexBlockCacheSizeOnce.Do(func() {
		maxIndexBlockCacheSize = int(0.1 * float64(memory.Allowed()))
	})
	return maxIndexBlockCacheSize
}

var (
	maxIndexBlockCacheSize     int
	maxIndexBlockCacheSizeOnce sync.Once
)

// part represents a searchable part containing time series data.
type part struct {
	ph partHeader

	// Filesystem path to the part.
	//
	// Empty for in-memory part.
	path string

	// Total size in bytes of part data.
	size uint64

	timestampsFile fs.MustReadAtCloser
	valuesFile     fs.MustReadAtCloser
	indexFile      fs.MustReadAtCloser

	metaindex          []metaindexRow
	metaindexSizeBytes uint64
}

// mustOpenFilePart opens file-based part from the given path.
func mustOpenFilePart(path string) *part {
	path = filepath.Clean(path)

	var ph partHeader
	ph.MustReadMetadata(path)

	metaindexPath := filepath.Join(path, metaindexFilename)
	metaindexFile := filestream.MustOpen(metaindexPath, true)
	metaindexSize := fs.MustFileSize(metaindexPath)

	// Open part files in parallel in order to speed up this process
	// on high-latency storage systems such as NFS and Ceph.

	var pro fs.ParallelReaderAtOpener

	timestampsPath := filepath.Join(path, timestampsFilename)
	valuesPath := filepath.Join(path, valuesFilename)
	indexPath := filepath.Join(path, indexFilename)

	var timestampsFile fs.MustReadAtCloser
	var timestampsSize uint64
	pro.Add(timestampsPath, &timestampsFile, &timestampsSize, true)

	var valuesFile fs.MustReadAtCloser
	var valuesSize uint64
	pro.Add(valuesPath, &valuesFile, &valuesSize, true)

	var indexFile fs.MustReadAtCloser
	var indexSize uint64
	pro.Add(indexPath, &indexFile, &indexSize, false)

	pro.Run()

	size := timestampsSize + valuesSize + indexSize + metaindexSize
	return newPart(&ph, path, size, metaindexFile, timestampsFile, valuesFile, indexFile)
}

// mustOpenRemotePart opens the part stored at path in objFS.
//
// files must contain sizes of the files in the parent directory of path.
func mustOpenRemotePart(objFS objectstorage.FS, partsFile string, path string, files map[string]uint64) *part {
	partName := filepath.Base(path)
	for _, filename := range []string{metadataFilename, metaindexFilename, timestampsFilename, valuesFilename, indexFilename} {
		if _, ok := files[partName+"/"+filename]; !ok {
			logger.Panicf("FATAL: part %q is listed in %q, but its file %q is missing in object storage; "+
				"ensure the object storage contents isn't corrupted; remove %q from %q in order to restore access to the remaining data",
				objFS.GetPath(path), objFS.GetPath(partsFile), filename, partName, objFS.GetPath(partsFile))
		}
	}

	var ph partHeader
	metadataPath := filepath.Join(path, metadataFilename)
	metadataFile, err := objFS.ReadFile(metadataPath)
	if err != nil {
		logger.Panicf("FATAL: cannot open metadata file %q: %s", objFS.GetPath(metadataPath), err)
	}
	ph.mustUnmarshalJSON(metadataFile, objFS.GetPath(path))

	metaindexPath := filepath.Join(path, metaindexFilename)
	metaindexFile, err := objFS.ReadFile(metaindexPath)
	if err != nil {
		logger.Panicf("FATAL: cannot open metaindex file %q: %s", objFS.GetPath(metaindexPath), err)
	}
	metaindexSize := uint64(len(metaindexFile))
	bb := &bytesutil.ByteBuffer{B: metaindexFile}
	metaindexReader := bb.NewReader()

	timestampsPath := filepath.Join(path, timestampsFilename)
	valuesPath := filepath.Join(path, valuesFilename)
	indexPath := filepath.Join(path, indexFilename)

	timestampsReader := objectstorage.NewReaderAt(objFS, timestampsPath)
	valuesReader := objectstorage.NewReaderAt(objFS, valuesPath)
	indexReader := objectstorage.NewReaderAt(objFS, indexPath)

	timestampsSize := files[partName+"/"+timestampsFilename]
	valuesSize := files[partName+"/"+valuesFilename]
	indexSize := files[partName+"/"+indexFilename]
	size := timestampsSize + valuesSize + indexSize + metaindexSize

	p := newPart(&ph, path, size, metaindexReader, timestampsReader, valuesReader, indexReader)
	return p
}

// newPart returns new part initialized with the given arguments.
//
// The returned part calls MustClose on all the files passed to newPart
// when calling part.MustClose.
func newPart(ph *partHeader, path string, size uint64, metaindexReader filestream.ReadCloser, timestampsFile, valuesFile, indexFile fs.MustReadAtCloser) *part {
	metaindex, err := unmarshalMetaindexRows(nil, metaindexReader)
	if err != nil {
		logger.Panicf("FATAL: cannot unmarshal metaindex data from %q: %s", path, err)
	}
	metaindexReader.MustClose()

	var p part
	p.ph = *ph
	p.path = path
	p.size = size
	p.timestampsFile = timestampsFile
	p.valuesFile = valuesFile
	p.indexFile = indexFile
	p.metaindex = metaindex
	p.metaindexSizeBytes = metaindexSizeBytes(metaindex)

	return &p
}

// String returns human-readable representation of p.
func (p *part) String() string {
	if len(p.path) > 0 {
		return p.path
	}
	return p.ph.String()
}

// MustClose closes all the part files.
func (p *part) MustClose() {
	// Close files in parallel in order to speed up this process on storage systems with high latency
	// such as NFS or Ceph.
	cs := []fs.MustCloser{
		p.timestampsFile,
		p.valuesFile,
		p.indexFile,
	}
	fs.MustCloseParallel(cs)

	ibCache.RemoveBlocksForPart(p)
}

func metaindexSizeBytes(metaindex []metaindexRow) uint64 {
	return uint64(cap(metaindex)) * uint64(unsafe.Sizeof(metaindexRow{}))
}

type indexBlock struct {
	bhs []blockHeader
}

func (idxb *indexBlock) SizeBytes() int {
	return cap(idxb.bhs) * int(unsafe.Sizeof(blockHeader{}))
}
