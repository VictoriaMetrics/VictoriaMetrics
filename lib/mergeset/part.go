package mergeset

import (
	"path"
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

var idxbCache = blockcache.NewCache(getMaxIndexBlocksCacheSize)
var ibCache = blockcache.NewCache(getMaxInmemoryBlocksCacheSize)
var ibSparseCache = blockcache.NewCache(getMaxInmemoryBlocksSparseCacheSize)

// SetIndexBlocksCacheSize overrides the default size of indexdb/indexBlocks cache
func SetIndexBlocksCacheSize(size int) {
	maxIndexBlockCacheSize = size
}

func getMaxIndexBlocksCacheSize() int {
	maxIndexBlockCacheSizeOnce.Do(func() {
		if maxIndexBlockCacheSize <= 0 {
			maxIndexBlockCacheSize = int(0.10 * float64(memory.Allowed()))
		}
	})
	return maxIndexBlockCacheSize
}

var (
	maxIndexBlockCacheSize     int
	maxIndexBlockCacheSizeOnce sync.Once
)

// SetDataBlocksCacheSize overrides the default size of indexdb/dataBlocks cache
func SetDataBlocksCacheSize(size int) {
	maxInmemoryBlockCacheSize = size
}

func getMaxInmemoryBlocksCacheSize() int {
	maxInmemoryBlockCacheSizeOnce.Do(func() {
		if maxInmemoryBlockCacheSize <= 0 {
			maxInmemoryBlockCacheSize = int(0.25 * float64(memory.Allowed()))
		}
	})
	return maxInmemoryBlockCacheSize
}

// SetDataBlocksSparseCacheSize overrides the default size of indexdb/dataBlocksSparse cache
func SetDataBlocksSparseCacheSize(size int) {
	maxInmemorySparseMergeCacheSize = size
}

func getMaxInmemoryBlocksSparseCacheSize() int {
	maxInmemoryBlockSparseCacheSizeOnce.Do(func() {
		if maxInmemorySparseMergeCacheSize <= 0 {
			maxInmemorySparseMergeCacheSize = int(0.05 * float64(memory.Allowed()))
		}
	})
	return maxInmemorySparseMergeCacheSize
}

var (
	maxInmemoryBlockCacheSize     int
	maxInmemoryBlockCacheSizeOnce sync.Once

	maxInmemorySparseMergeCacheSize     int
	maxInmemoryBlockSparseCacheSizeOnce sync.Once
)

type part struct {
	ph partHeader

	path string

	size uint64

	mrs                []metaindexRow
	metaindexSizeBytes uint64

	indexFile fs.MustReadAtCloser
	itemsFile fs.MustReadAtCloser
	lensFile  fs.MustReadAtCloser
}

func mustOpenFilePart(path string) *part {
	var ph partHeader
	ph.MustReadMetadata(path)

	metaindexPath := filepath.Join(path, metaindexFilename)
	metaindexFile := filestream.MustOpen(metaindexPath, true)
	metaindexSize := fs.MustFileSize(metaindexPath)

	// Open part files in parallel in order to speed up this process
	// on high-latency storage systems such as NFS or Ceph.

	var pro fs.ParallelReaderAtOpener

	indexPath := filepath.Join(path, indexFilename)
	itemsPath := filepath.Join(path, itemsFilename)
	lensPath := filepath.Join(path, lensFilename)

	// Keep OS readahead enabled for mergeset files.
	// Most of the time searches in these files read neighboring blocks.

	var indexFile fs.MustReadAtCloser
	var indexSize uint64
	pro.Add(indexPath, &indexFile, &indexSize, false)

	var itemsFile fs.MustReadAtCloser
	var itemsSize uint64
	pro.Add(itemsPath, &itemsFile, &itemsSize, false)

	var lensFile fs.MustReadAtCloser
	var lensSize uint64
	pro.Add(lensPath, &lensFile, &lensSize, false)

	pro.Run()

	size := metaindexSize + indexSize + itemsSize + lensSize
	return newPart(&ph, path, size, metaindexFile, indexFile, itemsFile, lensFile)
}

// mustOpenRemotePart opens the part stored at p in objFS.
//
// files must contain sizes of the files in the parent directory of p.
func mustOpenRemotePart(objFS objectstorage.FS, partsFile, p string, files map[string]uint64) *part {
	partName := filepath.Base(p)
	for _, filename := range []string{metadataFilename, metaindexFilename, indexFilename, itemsFilename, lensFilename} {
		if _, ok := files[path.Join(partName, filename)]; !ok {
			logger.Panicf("FATAL: part %q is listed in %q, but its file %q is missing in object storage; "+
				"ensure the object storage contents isn't corrupted; remove %q from %q in order to restore access to the remaining data; "+
				"then remove the -offload.cache.path directory (default is <-storageDataPath>/cache/objectstorage), since it may contain the previous copy of the edited file",
				objFS.GetPath(p), objFS.GetPath(partsFile), filename, partName, objFS.GetPath(partsFile))
		}
	}

	var ph partHeader
	metadataPath := path.Join(p, metadataFilename)
	metadata, err := objFS.ReadFile(metadataPath)
	if err != nil {
		logger.Panicf("FATAL: cannot read %q: %s", objFS.GetPath(metadataPath), err)
	}
	ph.mustUnmarshalJSON(metadata, objFS.GetPath(p))

	metaindexPath := path.Join(p, metaindexFilename)
	metaindex, err := objFS.ReadFile(metaindexPath)
	if err != nil {
		logger.Panicf("FATAL: cannot read %q: %s", objFS.GetPath(metaindexPath), err)
	}
	bb := &bytesutil.ByteBuffer{B: metaindex}
	metaindexReader := bb.NewReader()

	indexFile := objectstorage.NewReaderAt(objFS, path.Join(p, indexFilename))
	itemsFile := objectstorage.NewReaderAt(objFS, path.Join(p, itemsFilename))
	lensFile := objectstorage.NewReaderAt(objFS, path.Join(p, lensFilename))

	indexSize := files[path.Join(partName, indexFilename)]
	itemsSize := files[path.Join(partName, itemsFilename)]
	lensSize := files[path.Join(partName, lensFilename)]

	size := uint64(len(metaindex)) + indexSize + itemsSize + lensSize
	return newPart(&ph, p, size, metaindexReader, indexFile, itemsFile, lensFile)
}

func newPart(ph *partHeader, path string, size uint64, metaindexReader filestream.ReadCloser, indexFile, itemsFile, lensFile fs.MustReadAtCloser) *part {
	mrs, err := unmarshalMetaindexRows(nil, metaindexReader)
	if err != nil {
		logger.Panicf("FATAL: cannot unmarshal metaindexRows from %q: %s", path, err)
	}
	metaindexReader.MustClose()

	var p part
	p.path = path
	p.size = size
	p.mrs = mrs
	p.metaindexSizeBytes = metaindexSizeBytes(mrs)

	p.indexFile = indexFile
	p.itemsFile = itemsFile
	p.lensFile = lensFile

	p.ph.CopyFrom(ph)
	return &p
}

func (p *part) MustClose() {
	// Close files in parallel in order to speed up this process on storage systems with high latency
	// such as NFS or Ceph.
	cs := []fs.MustCloser{
		p.indexFile,
		p.itemsFile,
		p.lensFile,
	}
	fs.MustCloseParallel(cs)

	idxbCache.RemoveBlocksForPart(p)
	ibCache.RemoveBlocksForPart(p)
	ibSparseCache.RemoveBlocksForPart(p)
}

func metaindexSizeBytes(mrs []metaindexRow) uint64 {
	n := uint64(cap(mrs)) * uint64(unsafe.Sizeof(metaindexRow{}))
	for i := range mrs {
		n += uint64(cap(mrs[i].firstItem))
	}
	return n
}

type indexBlock struct {
	bhs []blockHeader

	// The buffer for holding the data referred by bhs
	buf []byte
}

func (idxb *indexBlock) SizeBytes() int {
	bhs := idxb.bhs[:cap(idxb.bhs)]
	n := int(unsafe.Sizeof(*idxb))
	for i := range bhs {
		n += bhs[i].SizeBytes()
	}
	return n
}
