package files

import (
	"io"
	"sync"
)

// copyBufs holds 256 KB buffers for writing uploads to disk. io.Copy's
// default 32 KB means 8x more write syscalls, which shows on a Pi's SD card
// or USB disk.
var copyBufs = sync.Pool{New: func() any { b := make([]byte, 256<<10); return &b }}

func copyBig(dst io.Writer, src io.Reader) (int64, error) {
	bp := copyBufs.Get().(*[]byte)
	defer copyBufs.Put(bp)
	// Hide ReaderFrom/WriterTo so CopyBuffer really uses our buffer.
	return io.CopyBuffer(struct{ io.Writer }{dst}, struct{ io.Reader }{src}, *bp)
}
