// Ported from mihomo (GPL-3.0) transport/snell/v4.go, commit 52edebd.
package snell

import (
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

const (
	nonceSize        = 12
	headerSize       = 7
	sealedHeaderSize = headerSize + 16
	frameVersion     = 4
	maxPayload       = 0x3fff

	// A salted first frame fills exactly one TCP segment; later ones grow a segment at a time.
	segmentSize        = 1460
	firstFrameOverhead = saltSize + sealedHeaderSize + 16
	frameOverhead      = sealedHeaderSize + 16
	initialPaddingMin  = 0x100
	initialPaddingSpan = 0x100
	burstIdle          = 30 * time.Second
)

var (
	errZeroChunk     = errors.New("snell: zero chunk")
	errInvalidHeader = errors.New("snell: invalid frame header")
	errFrameTooLarge = errors.New("snell: frame too large")
)

type frameReader struct {
	src     io.Reader
	aead    cipher.AEAD
	nonce   [nonceSize]byte
	header  [sealedHeaderSize]byte
	frame   []byte
	pending []byte
}

// fill blocks until payload is buffered; errZeroChunk reports the peer's half close.
func (r *frameReader) fill() error {
	if len(r.pending) > 0 {
		return nil
	}
	payload, err := r.readFrame()
	r.pending = payload
	return err
}

func (r *frameReader) Read(p []byte) (int, error) {
	if err := r.fill(); err != nil {
		return 0, err
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// packet returns what is left of the buffered frame, else the next frame whole.
func (r *frameReader) packet() ([]byte, error) {
	if err := r.fill(); err != nil {
		return nil, err
	}
	payload := r.pending
	r.pending = nil
	return payload, nil
}

func (r *frameReader) readFrame() ([]byte, error) {
	if _, err := io.ReadFull(r.src, r.header[:]); err != nil {
		return nil, err
	}
	header, err := r.aead.Open(r.header[:0], r.nonce[:], r.header[:], nil)
	advanceNonce(&r.nonce)
	if err != nil {
		return nil, fmt.Errorf("snell: open frame header: %w", err)
	}
	if header[0] != frameVersion {
		return nil, errInvalidHeader
	}
	padding := int(binary.BigEndian.Uint16(header[3:5]))
	size := int(binary.BigEndian.Uint16(header[5:7]))
	if size == 0 {
		if padding != 0 {
			return nil, errInvalidHeader
		}
		return nil, errZeroChunk
	}
	if size > maxPayload || padding > maxPayload {
		return nil, errFrameTooLarge
	}

	total := padding + size + r.aead.Overhead()
	r.frame = slices.Grow(r.frame[:0], total)[:total]
	if _, err := io.ReadFull(r.src, r.frame); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	sealed := r.frame[padding:]
	swapPadding(r.frame[:padding], sealed)
	payload, err := r.aead.Open(sealed[:0], r.nonce[:], sealed, nil)
	advanceNonce(&r.nonce)
	if err != nil {
		return nil, fmt.Errorf("snell: open frame payload: %w", err)
	}
	return payload, nil
}

type frameWriter struct {
	// Two writers sharing a nonce would break the cipher, so every frame is serialized.
	mu             sync.Mutex
	dst            io.Writer
	aead           cipher.AEAD
	nonce          [nonceSize]byte
	salt           [saltSize]byte
	header         [headerSize]byte
	saltSent       bool
	initialPadding int
	payloadLimit   int
	lastWrite      time.Time
	frame          []byte
}

func newFrameWriter(dst io.Writer, psk []byte) (*frameWriter, error) {
	writer := &frameWriter{dst: dst, initialPadding: initialPaddingMin + rand.IntN(initialPaddingSpan)}
	_, _ = crand.Read(writer.salt[:])
	aead, err := newAEAD(psk, writer.salt[:])
	if err != nil {
		return nil, err
	}
	writer.aead = aead
	return writer, nil
}

// Write never emits a zero chunk: an empty write is nothing, closeWrite is the half close.
func (w *frameWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	written := 0
	for written < len(p) {
		end := min(written+w.nextPayloadLimit(), len(p))
		if err := w.writeFrame(p[written:end]); err != nil {
			return written, err
		}
		written = end
	}
	return written, nil
}

// writePacket keeps a datagram in one frame, which is its boundary on the wire.
func (w *frameWriter) writePacket(p []byte) error {
	if len(p) == 0 || len(p) > maxPayload {
		return errFrameTooLarge
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writeFrame(p)
}

func (w *frameWriter) closeWrite() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writeFrame(nil)
}

func (w *frameWriter) nextPayloadLimit() int {
	now := time.Now()
	limit := w.payloadLimit
	switch {
	case w.lastWrite.IsZero():
		limit = segmentSize - firstFrameOverhead - w.initialPadding
	case now.Sub(w.lastWrite) > burstIdle:
		limit = segmentSize - frameOverhead
	}
	w.lastWrite = now
	w.payloadLimit = min(limit+segmentSize-frameOverhead, maxPayload)
	return limit
}

func (w *frameWriter) writeFrame(payload []byte) error {
	padding := 0
	if !w.saltSent && len(payload) > 0 {
		padding = w.initialPadding
	}
	w.header = [headerSize]byte{frameVersion}
	binary.BigEndian.PutUint16(w.header[3:5], uint16(padding))
	binary.BigEndian.PutUint16(w.header[5:7], uint16(len(payload)))

	frame := w.frame[:0]
	if !w.saltSent {
		frame = append(frame, w.salt[:]...)
		w.saltSent = true
	}
	frame = w.aead.Seal(frame, w.nonce[:], w.header[:], nil)
	advanceNonce(&w.nonce)
	if len(payload) > 0 {
		start := len(frame)
		frame = slices.Grow(frame, padding+len(payload)+w.aead.Overhead())[:start+padding]
		frame = w.aead.Seal(frame, w.nonce[:], payload, nil)
		advanceNonce(&w.nonce)
		fillPadding(frame[start:start+padding], frame[start+padding:])
		swapPadding(frame[start:start+padding], frame[start+padding:])
	}
	w.frame = frame
	_, err := w.dst.Write(frame)
	return err
}

// swapPadding trades every other leading byte, so neither region is plain ciphertext.
func swapPadding(padding, sealed []byte) {
	for i := 0; i < min(len(padding), len(sealed)); i += 2 {
		padding[i], sealed[i] = sealed[i], padding[i]
	}
}

// fillPadding skews the frame's ratio of one bits to zero bits away from the even split
// of ciphertext, toward 1.6-1.7 or 0.4-0.5, when the padding is long enough to reach it.
func fillPadding(padding, sealed []byte) {
	if len(padding) == 0 {
		return
	}
	paddingOnes, reachable := skewedOnes(len(padding), sealed)
	if !reachable {
		_, _ = crand.Read(padding)
		return
	}
	set := make([]bool, 8*len(padding))
	for i := range paddingOnes {
		set[i] = true
	}
	rand.Shuffle(len(set), func(i, j int) { set[i], set[j] = set[j], set[i] })
	clear(padding)
	for i, one := range set {
		if one {
			padding[i/8] |= 1 << (i % 8)
		}
	}
}

// skewedOnes is how many one bits the padding needs; ciphertext already skewed is left alone.
func skewedOnes(paddingSize int, sealed []byte) (paddingOnes int, reachable bool) {
	ones := 0
	for _, b := range sealed[:len(sealed)&^3] {
		ones += bits.OnesCount8(b)
	}
	zeros := 8*len(sealed) - ones
	if zeros <= 0 {
		return 0, false
	}
	if ratio := float64(ones) / float64(zeros); ratio <= 0.5 || ratio >= 1.6 {
		return 0, false
	}
	target := 1.6
	if zeros < ones {
		target = 0.4
	}
	target += rand.Float64() / 10
	totalBits := 8 * (paddingSize + len(sealed))
	paddingOnes = int(float64(totalBits)*(target/(target+1)) - float64(ones))
	return paddingOnes, paddingOnes >= 0 && paddingOnes <= 8*paddingSize
}

func advanceNonce(nonce *[nonceSize]byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}
