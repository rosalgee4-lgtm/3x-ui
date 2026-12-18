// Ported from sing-box protocol/naive (GPL-3.0): the padding header and first-frames padding.
package naive

import (
	"encoding/binary"
	"io"
	"math/rand/v2"
)

const (
	// NaiveProxy pads only the first reads and writes of a tunnel, in each direction.
	paddedFrameCount   = 8
	paddedFrameHeader  = 3
	maxPaddedPayload   = 65535
	maxPaddingSize     = 255
	paddingHeaderName  = "Padding"
	paddingHeaderChars = "!#$()+<>?@[]^`{}"
)

// paddingHeaderValue varies the response HEADERS frame length; none of its symbols
// is Huffman coded, so HPACK cannot shrink it back.
func paddingHeaderValue() string {
	value := make([]byte, 30+rand.IntN(32))
	bits := rand.Uint64()
	for i := range 16 {
		value[i] = paddingHeaderChars[bits&15]
		bits >>= 4
	}
	for i := 16; i < len(value); i++ {
		value[i] = '~'
	}
	return string(value)
}

// paddedReader strips [uint16 payload size][uint8 padding size][payload][padding] frames.
type paddedReader struct {
	source      io.Reader
	framesLeft  int
	payloadLeft int
	paddingLeft int
}

func newPaddedReader(source io.Reader) *paddedReader {
	return &paddedReader{source: source, framesLeft: paddedFrameCount}
}

func (r *paddedReader) Read(p []byte) (int, error) {
	for r.payloadLeft == 0 {
		if err := r.skipPadding(); err != nil {
			return 0, err
		}
		if r.framesLeft == 0 {
			return r.source.Read(p)
		}
		var header [paddedFrameHeader]byte
		if _, err := io.ReadFull(r.source, header[:]); err != nil {
			return 0, err
		}
		r.framesLeft--
		r.payloadLeft = int(binary.BigEndian.Uint16(header[:2]))
		r.paddingLeft = int(header[2])
	}
	if len(p) > r.payloadLeft {
		p = p[:r.payloadLeft]
	}
	n, err := r.source.Read(p)
	r.payloadLeft -= n
	if err == io.EOF && (r.payloadLeft > 0 || r.paddingLeft > 0) {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (r *paddedReader) skipPadding() error {
	if r.paddingLeft == 0 {
		return nil
	}
	var padding [maxPaddingSize]byte
	_, err := io.ReadFull(r.source, padding[:r.paddingLeft])
	r.paddingLeft = 0
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// paddedWriter frames the first writes; each frame is one write so it leaves as one record.
type paddedWriter struct {
	sink       io.Writer
	framesLeft int
}

func newPaddedWriter(sink io.Writer) *paddedWriter {
	return &paddedWriter{sink: sink, framesLeft: paddedFrameCount}
}

func (w *paddedWriter) Write(p []byte) (int, error) {
	written := 0
	for w.framesLeft > 0 && len(p) > 0 {
		payload := p[:min(len(p), maxPaddedPayload)]
		paddingSize := rand.IntN(maxPaddingSize + 1)
		frame := make([]byte, paddedFrameHeader+len(payload)+paddingSize)
		binary.BigEndian.PutUint16(frame, uint16(len(payload)))
		frame[2] = byte(paddingSize)
		copy(frame[paddedFrameHeader:], payload)
		if _, err := w.sink.Write(frame); err != nil {
			return written, err
		}
		w.framesLeft--
		written += len(payload)
		p = p[len(payload):]
	}
	if len(p) == 0 {
		return written, nil
	}
	n, err := w.sink.Write(p)
	return written + n, err
}
