package legacy

import (
	"bytes"
	"encoding/binary"
	"time"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// ParsePreviewDat splits a youtube-dl-viewer prev_*.dat into its JPEG frames (little-endian):
// byte N, N × {int64 offset, int32 length}, then the blobs.
func ParsePreviewDat(data []byte) ([][]byte, error) {
	if len(data) < 1 {
		return nil, exerr.New(yotto.ErrValidation, "preview file is empty").Build()
	}
	n := int(data[0])
	if n == 0 {
		return nil, exerr.New(yotto.ErrValidation, "preview file has no frames").Build()
	}
	header := 1 + 12*n
	if len(data) < header {
		return nil, exerr.New(yotto.ErrValidation, "preview header truncated").Int("frames", n).Int("size", len(data)).Build()
	}
	frames := make([][]byte, n)
	for i := range n {
		off := int64(binary.LittleEndian.Uint64(data[1+12*i:]))
		ln := int64(int32(binary.LittleEndian.Uint32(data[1+12*i+8:])))
		if off < int64(header) || off > int64(len(data)) || ln <= 0 || ln > int64(len(data))-off {
			return nil, exerr.New(yotto.ErrValidation, "preview frame out of range").Int("frame", i).Int64("offset", off).Int64("length", ln).Int("size", len(data)).Build()
		}
		frames[i] = data[off : off+ln]
	}
	return frames, nil
}

// Legacy thumbnail blob order; ThumbBlobM is 320×180 (fit), ThumbBlobOriginal the unchanged sidecar image.
const (
	ThumbBlobXS = iota
	ThumbBlobS
	ThumbBlobM
	ThumbBlobOriginal
	thumbBlobCount
)

var thumbMagic = []byte{24, 34, 52}

const thumbHeaderSize = 4 + 8 + thumbBlobCount*10

type ThumbDat struct {
	Created time.Time
	// Blobs in ThumbBlob* order; nil when the header lists no data. The format codes of the header are not kept:
	// youtube-dl-viewer wrote the source format there, not the encoding of the blob.
	Blobs [thumbBlobCount][]byte
}

// ParseThumbDat reads a youtube-dl-viewer thumb_*.dat (little-endian): bytes 24 34 52, version 1, int64 created
// (unix seconds), 4 × {int32 offset, int32 size, uint16 format}, then the blobs.
func ParseThumbDat(data []byte) (*ThumbDat, error) {
	if len(data) < thumbHeaderSize {
		return nil, exerr.New(yotto.ErrValidation, "thumbnail header truncated").Int("size", len(data)).Build()
	}
	if !bytes.Equal(data[:3], thumbMagic) {
		return nil, exerr.New(yotto.ErrValidation, "not a thumbnail file (magic)").Build()
	}
	if data[3] != 1 {
		return nil, exerr.New(yotto.ErrValidation, "unknown thumbnail file version").Int("version", int(data[3])).Build()
	}
	res := &ThumbDat{Created: time.Unix(int64(binary.LittleEndian.Uint64(data[4:])), 0)}
	for i := range thumbBlobCount {
		p := 12 + 10*i
		off := int64(int32(binary.LittleEndian.Uint32(data[p:])))
		ln := int64(int32(binary.LittleEndian.Uint32(data[p+4:])))
		if ln == 0 {
			continue
		}
		if off < thumbHeaderSize || ln < 0 || off+ln > int64(len(data)) {
			return nil, exerr.New(yotto.ErrValidation, "thumbnail blob out of range").Int("blob", i).Int64("offset", off).Int64("length", ln).Int("size", len(data)).Build()
		}
		res.Blobs[i] = data[off : off+ln]
	}
	return res, nil
}

// SniffImage names the image format by its magic bytes ("jpeg", "png", "webp", "gif", "bmp", "tiff") or "".
func SniffImage(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpeg"
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp"
	case len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))):
		return "gif"
	case len(b) >= 2 && b[0] == 'B' && b[1] == 'M':
		return "bmp"
	case len(b) >= 4 && (bytes.Equal(b[:4], []byte("II*\x00")) || bytes.Equal(b[:4], []byte("MM\x00*"))):
		return "tiff"
	}
	return ""
}

// isWebM checks the EBML magic of a Matroska/WebM file.
func isWebM(head []byte) bool {
	return len(head) >= 4 && bytes.Equal(head[:4], []byte{0x1A, 0x45, 0xDF, 0xA3})
}
