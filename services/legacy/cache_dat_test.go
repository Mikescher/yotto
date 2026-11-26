package legacy

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"yotto/services/media"
)

// writePreviewDat mirrors PreviewGenJob.cs: byte N, N × {int64 position, int32 length}, then the JPEGs.
func writePreviewDat(frames [][]byte) []byte {
	var b bytes.Buffer
	b.WriteByte(byte(len(frames)))
	pos := int64(1 + 12*len(frames))
	for _, f := range frames {
		_ = binary.Write(&b, binary.LittleEndian, pos)
		_ = binary.Write(&b, binary.LittleEndian, int32(len(f)))
		pos += int64(len(f))
	}
	for _, f := range frames {
		b.Write(f)
	}
	return b.Bytes()
}

// writeThumbDat mirrors ThumbnailGenJob.cs: 24 34 52 1, int64 created, 4 × {int32 offset, int32 size, uint16 format}
// (always the source format), then xs, s, m and the original.
func writeThumbDat(created time.Time, blobs [4][]byte, format uint16) []byte {
	var b bytes.Buffer
	b.Write([]byte{24, 34, 52, 1})
	_ = binary.Write(&b, binary.LittleEndian, created.Unix())
	pos := int32(thumbHeaderSize)
	for _, bl := range blobs {
		_ = binary.Write(&b, binary.LittleEndian, pos)
		_ = binary.Write(&b, binary.LittleEndian, int32(len(bl)))
		_ = binary.Write(&b, binary.LittleEndian, format)
		pos += int32(len(bl))
	}
	for _, bl := range blobs {
		b.Write(bl)
	}
	return b.Bytes()
}

func testJPEG(t *testing.T, w int, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for p := 0; p < len(img.Pix); p += 4 {
		img.Pix[p], img.Pix[p+1], img.Pix[p+2], img.Pix[p+3] = c.R, c.G, c.B, 255
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestParsePreviewDat(t *testing.T) {
	frames := [][]byte{[]byte("one"), []byte("second"), []byte("3")}
	data := writePreviewDat(frames)
	if len(data) != 1+36+10 {
		t.Fatalf("size %d", len(data))
	}
	got, err := ParsePreviewDat(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || string(got[0]) != "one" || string(got[1]) != "second" || string(got[2]) != "3" {
		t.Fatalf("frames %q", got)
	}

	for name, bad := range map[string][]byte{
		"empty":            {},
		"no frames":        {0},
		"header truncated": data[:20],
		"blob truncated":   data[:len(data)-1],
	} {
		if _, err := ParsePreviewDat(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseThumbDat(t *testing.T) {
	created := time.Unix(1700000000, 0)
	blobs := [4][]byte{[]byte("xs"), []byte("small"), []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), {0xFF, 0xD8, 0xFF, 0xE0}}
	data := writeThumbDat(created, blobs, 110)
	if len(data) != 52+2+5+16+4 {
		t.Fatalf("size %d", len(data))
	}
	td, err := ParseThumbDat(data)
	if err != nil {
		t.Fatal(err)
	}
	if !td.Created.Equal(created) {
		t.Errorf("created %v", td.Created)
	}
	for i := range blobs {
		if !bytes.Equal(td.Blobs[i], blobs[i]) {
			t.Errorf("blob %d: %q", i, td.Blobs[i])
		}
	}
	// the header claims JPEG (110) for all blobs; sniffing finds the real formats
	if SniffImage(td.Blobs[ThumbBlobM]) != "webp" || SniffImage(td.Blobs[ThumbBlobOriginal]) != "jpeg" || SniffImage(td.Blobs[ThumbBlobXS]) != "" {
		t.Error("sniffing")
	}

	wrongMagic := append([]byte{}, data...)
	wrongMagic[0] = 25
	wrongVersion := append([]byte{}, data...)
	wrongVersion[3] = 2
	for name, bad := range map[string][]byte{
		"truncated header": data[:40],
		"magic":            wrongMagic,
		"version":          wrongVersion,
		"blob truncated":   data[:len(data)-2],
	} {
		if _, err := ParseThumbDat(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestSniffImage(t *testing.T) {
	for want, b := range map[string][]byte{
		"jpeg": {0xFF, 0xD8, 0xFF, 0xDB},
		"png":  []byte("\x89PNG\r\n\x1a\n...."),
		"webp": []byte("RIFF1234WEBPVP8L"),
		"gif":  []byte("GIF89a..."),
		"bmp":  []byte("BM......"),
		"":     []byte("RIFF1234WAVE"),
	} {
		if got := SniffImage(b); got != want {
			t.Errorf("%q: %q, want %q", b, got, want)
		}
	}
}

func TestConvertLegacyPreview(t *testing.T) {
	// 100 s: step 5 s → 20 frames, legacy frames are 480 px wide; one broken frame is filled from its neighbour
	frames := make([][]byte, 20)
	for i := range frames {
		frames[i] = testJPEG(t, 480, 270, color.RGBA{R: uint8(10 * i), G: 100, B: 50})
	}
	frames[3] = []byte("broken")
	sprite, meta, err := ConvertLegacyPreview(writePreviewDat(frames), 100)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Frames != 20 || meta.Cols != 8 || meta.Rows != 3 || meta.W != media.FrameW || meta.H != media.FrameH || meta.Step != 5 {
		t.Fatalf("meta %+v", meta)
	}
	if meta.Times[0] != 0 || meta.Times[1] != 5 || meta.Times[19] != 95 {
		t.Errorf("times %v", meta.Times)
	}
	if b := sprite.Bounds(); b.Dx() != 8*media.FrameW || b.Dy() != 3*media.FrameH {
		t.Fatalf("sprite %v", b)
	}
	cell := func(i int) color.RGBA {
		return sprite.RGBAAt((i%8)*media.FrameW+media.FrameW/2, (i/8)*media.FrameH+media.FrameH/2)
	}
	if c := cell(5); c.R < 40 || c.R > 60 || c.G < 90 || c.G > 110 {
		t.Errorf("cell 5 %v", c)
	}
	if cell(3) != cell(2) {
		t.Errorf("broken frame not filled: %v / %v", cell(3), cell(2))
	}

	// a 4:3 frame is pillarboxed
	sp, _, err := ConvertLegacyPreview(writePreviewDat([][]byte{testJPEG(t, 480, 360, color.RGBA{R: 255, G: 255, B: 255})}), 10)
	if err != nil {
		t.Fatal(err)
	}
	if c := sp.RGBAAt(5, 90); c.R != 0 {
		t.Errorf("left bar not black: %v", c)
	}
	if c := sp.RGBAAt(160, 90); c.R < 240 {
		t.Errorf("centre not white: %v", c)
	}

	if _, _, err := ConvertLegacyPreview(writePreviewDat([][]byte{[]byte("x"), []byte("y")}), 10); err == nil {
		t.Error("all frames broken: no error")
	}
}

func TestParsePreviewDatOverflow(t *testing.T) {
	data := make([]byte, 1+12+4)
	data[0] = 1
	binary.LittleEndian.PutUint64(data[1:], 0x7FFFFFFFFFFFFFFF)
	binary.LittleEndian.PutUint32(data[9:], 1)
	if _, err := ParsePreviewDat(data); err == nil {
		t.Fatal("no error for an out-of-range frame")
	}
}
