package naive

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/iotest"
)

func TestPaddedWriterSplitsAWriteNoFrameCanHold(t *testing.T) {
	payload := randomBytes(t, 150000)
	var wire bytes.Buffer
	if n, err := newPaddedWriter(&wire).Write(payload); err != nil || n != len(payload) {
		t.Fatalf("Write returned %d, %v; want %d", n, err, len(payload))
	}

	decoder := &specReader{source: &wire}
	decoded, err := io.ReadAll(decoder)
	if err != nil {
		t.Fatalf("decode padded stream: %v", err)
	}
	if !bytes.Equal(decoded, payload) {
		t.Fatal("payload changed between the padded writer and a spec decoder")
	}
	if want := []int{65535, 65535, 150000 - 2*65535}; !slices.Equal(decoder.frameSizes, want) {
		t.Fatalf("frames carry %v bytes, want %v", decoder.frameSizes, want)
	}
}

// encodeForReader frames payloads with the test's own encoder, then appends the raw tail.
func encodeForReader(t *testing.T, framed [][]byte, rawTail []byte) []byte {
	t.Helper()
	var wire bytes.Buffer
	encoder := &specWriter{sink: &wire}
	for _, payload := range framed {
		mustWrite(t, encoder, payload)
	}
	wire.Write(rawTail)
	return wire.Bytes()
}

func TestPaddedReaderReassemblesFramesHoweverTheyArrive(t *testing.T) {
	// An empty frame and one larger than any read buffer sit among the 8 padded ones.
	framed := [][]byte{
		[]byte("first"),
		{},
		randomBytes(t, 65535),
		[]byte("x"),
		randomBytes(t, 3000),
		[]byte("sixth"),
		{},
		[]byte("eighth"),
	}
	rawTail := []byte("\x00\x05\x02 raw bytes that only look like a frame header")
	wire := encodeForReader(t, framed, rawTail)
	want := append(bytes.Join(framed, nil), rawTail...)

	deliveries := map[string]func(io.Reader) io.Reader{
		"whole":        func(r io.Reader) io.Reader { return r },
		"byte by byte": iotest.OneByteReader,
		"in halves":    iotest.HalfReader,
	}
	for name, deliver := range deliveries {
		t.Run(name, func(t *testing.T) {
			got, err := io.ReadAll(newPaddedReader(deliver(bytes.NewReader(wire))))
			if err != nil {
				t.Fatalf("read padded stream: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("decoded %d bytes that differ from the %d sent", len(got), len(want))
			}
		})
	}
}

func TestPaddedReaderReportsAStreamCutInsideAFrame(t *testing.T) {
	// One frame: 3 header bytes, "payload", 255 padding bytes.
	wire := encodeForReader(t, [][]byte{{}, []byte("payload")}, nil)[3:]
	cuts := []struct {
		name string
		keep int
		want error
	}{
		{"between frames", len(wire), nil},
		{"inside the header", 2, io.ErrUnexpectedEOF},
		{"inside the payload", 3 + 4, io.ErrUnexpectedEOF},
		{"before the padding", 3 + len("payload"), io.ErrUnexpectedEOF},
		{"inside the padding", 3 + len("payload") + 100, io.ErrUnexpectedEOF},
	}
	// An HTTP/2 body may hand over its last bytes and io.EOF in one Read.
	endings := map[string]func(io.Reader) io.Reader{
		"EOF on its own":     func(r io.Reader) io.Reader { return r },
		"EOF with last data": iotest.DataErrReader,
	}
	for ending, deliver := range endings {
		for _, tc := range cuts {
			t.Run(ending+"/"+tc.name, func(t *testing.T) {
				_, err := io.ReadAll(newPaddedReader(deliver(bytes.NewReader(wire[:tc.keep]))))
				if !errors.Is(err, tc.want) {
					t.Fatalf("stream cut %s ended with %v, want %v", tc.name, err, tc.want)
				}
			})
		}
	}
}
