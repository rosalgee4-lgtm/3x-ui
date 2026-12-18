// Ported from mihomo (GPL-3.0) transport/snell and transport/simple-obfs client halves, commit 52edebd.
// It shares no framing code with the server, so each side checks the other's wire format.
package snell

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

const referenceMaxLength = 0x3fff

var errReferenceZeroChunk = errors.New("reference client: zero chunk")

func referenceAEAD(t testing.TB, psk, salt []byte) cipher.AEAD {
	t.Helper()
	block, err := aes.NewCipher(argon2.IDKey(psk, salt, 3, 8, 1, 32)[:16])
	if err != nil {
		t.Fatalf("reference client: cipher: %v", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("reference client: gcm: %v", err)
	}
	return aead
}

func referenceIncrement(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}

func referenceSwapPadding(padding, payloadCipher []byte) {
	limit := min(len(padding), len(payloadCipher))
	for i := 0; i < limit; i += 2 {
		padding[i], payloadCipher[i] = payloadCipher[i], padding[i]
	}
}

type referenceReader struct {
	src   io.Reader
	aead  cipher.AEAD
	nonce [12]byte
	buf   []byte
}

func (r *referenceReader) Read(b []byte) (int, error) {
	if len(r.buf) == 0 {
		payload, err := r.readFrame()
		if err != nil {
			return 0, err
		}
		r.buf = payload
	}
	n := copy(b, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *referenceReader) readFrame() ([]byte, error) {
	headerCipher := make([]byte, 7+16)
	if _, err := io.ReadFull(r.src, headerCipher); err != nil {
		return nil, err
	}
	header, err := r.aead.Open(headerCipher[:0], r.nonce[:], headerCipher, nil)
	referenceIncrement(r.nonce[:])
	if err != nil {
		return nil, fmt.Errorf("reference client: frame header: %w", err)
	}
	if len(header) != 7 || header[0] != 4 {
		return nil, errors.New("reference client: invalid frame header")
	}
	paddingLength := int(binary.BigEndian.Uint16(header[3:5]))
	payloadLength := int(binary.BigEndian.Uint16(header[5:7]))
	if payloadLength == 0 {
		if paddingLength != 0 {
			return nil, errors.New("reference client: zero chunk with padding")
		}
		return nil, errReferenceZeroChunk
	}
	if payloadLength > referenceMaxLength || paddingLength > referenceMaxLength {
		return nil, errors.New("reference client: frame too large")
	}
	frame := make([]byte, paddingLength+payloadLength+r.aead.Overhead())
	if _, err := io.ReadFull(r.src, frame); err != nil {
		return nil, err
	}
	if paddingLength > 0 {
		referenceSwapPadding(frame[:paddingLength], frame[paddingLength:])
	}
	payloadCipher := frame[paddingLength:]
	payload, err := r.aead.Open(payloadCipher[:0], r.nonce[:], payloadCipher, nil)
	referenceIncrement(r.nonce[:])
	if err != nil {
		return nil, fmt.Errorf("reference client: frame payload: %w", err)
	}
	return payload, nil
}

// referenceWriter pads its first frame with random bytes; readers never inspect padding.
type referenceWriter struct {
	dst      io.Writer
	aead     cipher.AEAD
	nonce    [12]byte
	salt     [16]byte
	saltSent bool
	padding  int
}

func newReferenceWriter(t testing.TB, dst io.Writer, psk []byte) *referenceWriter {
	t.Helper()
	writer := &referenceWriter{dst: dst}
	var paddingDelta [1]byte
	rand.Read(writer.salt[:])
	rand.Read(paddingDelta[:])
	writer.padding = 0x100 + int(paddingDelta[0])
	writer.aead = referenceAEAD(t, psk, writer.salt[:])
	return writer
}

func (w *referenceWriter) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, w.writeFrame(nil)
	}
	for written := 0; written < len(b); {
		end := min(written+referenceMaxLength, len(b))
		if err := w.writeFrame(b[written:end]); err != nil {
			return written, err
		}
		written = end
	}
	return len(b), nil
}

func (w *referenceWriter) writeFrame(payload []byte) error {
	paddingLength := 0
	if !w.saltSent && len(payload) > 0 {
		paddingLength = w.padding
	}
	header := make([]byte, 7)
	header[0] = 4
	binary.BigEndian.PutUint16(header[3:5], uint16(paddingLength))
	binary.BigEndian.PutUint16(header[5:7], uint16(len(payload)))
	headerCipher := w.aead.Seal(nil, w.nonce[:], header, nil)
	referenceIncrement(w.nonce[:])

	var payloadCipher []byte
	if len(payload) > 0 {
		payloadCipher = w.aead.Seal(nil, w.nonce[:], payload, nil)
		referenceIncrement(w.nonce[:])
	}
	var frame []byte
	if !w.saltSent {
		frame = append(frame, w.salt[:]...)
		w.saltSent = true
	}
	frame = append(frame, headerCipher...)
	if paddingLength > 0 {
		padding := make([]byte, paddingLength)
		rand.Read(padding)
		referenceSwapPadding(padding, payloadCipher)
		frame = append(frame, padding...)
	}
	frame = append(frame, payloadCipher...)
	_, err := w.dst.Write(frame)
	return err
}

type httpObfsClient struct {
	conn         net.Conn
	reader       *bufio.Reader
	host         string
	firstRequest bool
	firstReply   bool
}

func (o *httpObfsClient) Write(b []byte) (int, error) {
	if !o.firstRequest {
		return o.conn.Write(b)
	}
	o.firstRequest = false
	key := make([]byte, 16)
	rand.Read(key)
	request, err := http.NewRequest(http.MethodGet, "http://"+o.host+"/", bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	request.Header.Set("User-Agent", "curl/7.54.0")
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Sec-WebSocket-Key", base64.URLEncoding.EncodeToString(key))
	request.ContentLength = int64(len(b))
	return len(b), request.Write(o.conn)
}

func (o *httpObfsClient) Read(b []byte) (int, error) {
	if o.firstReply {
		response, err := http.ReadResponse(o.reader, nil)
		if err != nil {
			return 0, err
		}
		if response.StatusCode != http.StatusSwitchingProtocols || response.Header.Get("Upgrade") != "websocket" {
			return 0, fmt.Errorf("reference client: http obfs answered %s", response.Status)
		}
		o.firstReply = false
	}
	return o.reader.Read(b)
}

type tlsObfsClient struct {
	conn         net.Conn
	reader       *bufio.Reader
	server       string
	remain       int
	firstRequest bool
	firstReply   bool
}

func (o *tlsObfsClient) Read(b []byte) (int, error) {
	for o.remain == 0 {
		// ServerHello, ChangeCipherSpec and a record header precede the first payload.
		skip := 3
		if o.firstReply {
			o.firstReply = false
			skip = 105
		}
		if _, err := o.reader.Discard(skip); err != nil {
			return 0, err
		}
		var size [2]byte
		if _, err := io.ReadFull(o.reader, size[:]); err != nil {
			return 0, err
		}
		o.remain = int(binary.BigEndian.Uint16(size[:]))
	}
	n, err := o.reader.Read(b[:min(len(b), o.remain)])
	o.remain -= n
	return n, err
}

func (o *tlsObfsClient) Write(b []byte) (int, error) {
	for i := 0; i < len(b); i += 1 << 14 {
		chunk := b[i:min(i+1<<14, len(b))]
		var record []byte
		if o.firstRequest {
			o.firstRequest = false
			record = referenceClientHello(chunk, o.server)
		} else {
			record = append([]byte{0x17, 0x03, 0x03, byte(len(chunk) >> 8), byte(len(chunk))}, chunk...)
		}
		if _, err := o.conn.Write(record); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

func referenceClientHello(data []byte, server string) []byte {
	random := make([]byte, 28)
	sessionID := make([]byte, 32)
	rand.Read(random)
	rand.Read(sessionID)

	buf := &bytes.Buffer{}
	buf.Write([]byte{22, 0x03, 0x01})
	binary.Write(buf, binary.BigEndian, uint16(212+len(data)+len(server)))
	buf.Write([]byte{1, 0})
	binary.Write(buf, binary.BigEndian, uint16(208+len(data)+len(server)))
	buf.Write([]byte{0x03, 0x03})
	binary.Write(buf, binary.BigEndian, uint32(time.Now().Unix()))
	buf.Write(random)
	buf.WriteByte(32)
	buf.Write(sessionID)
	buf.Write([]byte{0x00, 0x38})
	buf.Write([]byte{
		0xc0, 0x2c, 0xc0, 0x30, 0x00, 0x9f, 0xcc, 0xa9, 0xcc, 0xa8, 0xcc, 0xaa, 0xc0, 0x2b, 0xc0, 0x2f,
		0x00, 0x9e, 0xc0, 0x24, 0xc0, 0x28, 0x00, 0x6b, 0xc0, 0x23, 0xc0, 0x27, 0x00, 0x67, 0xc0, 0x0a,
		0xc0, 0x14, 0x00, 0x39, 0xc0, 0x09, 0xc0, 0x13, 0x00, 0x33, 0x00, 0x9d, 0x00, 0x9c, 0x00, 0x3d,
		0x00, 0x3c, 0x00, 0x35, 0x00, 0x2f, 0x00, 0xff,
	})
	buf.Write([]byte{0x01, 0x00})
	binary.Write(buf, binary.BigEndian, uint16(79+len(data)+len(server)))
	buf.Write([]byte{0x00, 0x23})
	binary.Write(buf, binary.BigEndian, uint16(len(data)))
	buf.Write(data)
	buf.Write([]byte{0x00, 0x00})
	binary.Write(buf, binary.BigEndian, uint16(len(server)+5))
	binary.Write(buf, binary.BigEndian, uint16(len(server)+3))
	buf.WriteByte(0)
	binary.Write(buf, binary.BigEndian, uint16(len(server)))
	buf.WriteString(server)
	buf.Write([]byte{0x00, 0x0b, 0x00, 0x04, 0x03, 0x01, 0x00, 0x02})
	buf.Write([]byte{0x00, 0x0a, 0x00, 0x0a, 0x00, 0x08, 0x00, 0x1d, 0x00, 0x17, 0x00, 0x19, 0x00, 0x18})
	buf.Write([]byte{
		0x00, 0x0d, 0x00, 0x20, 0x00, 0x1e, 0x06, 0x01, 0x06, 0x02, 0x06, 0x03, 0x05,
		0x01, 0x05, 0x02, 0x05, 0x03, 0x04, 0x01, 0x04, 0x02, 0x04, 0x03, 0x03, 0x01,
		0x03, 0x02, 0x03, 0x03, 0x02, 0x01, 0x02, 0x02, 0x02, 0x03,
	})
	buf.Write([]byte{0x00, 0x16, 0x00, 0x00})
	buf.Write([]byte{0x00, 0x17, 0x00, 0x00})
	return buf.Bytes()
}

// serverRefusal is the server's refusal of a request, as the client decodes it.
type serverRefusal struct {
	code    byte
	message string
}

func (e *serverRefusal) Error() string {
	return fmt.Sprintf("server reported code: %d, message: %s", e.code, e.message)
}

type snellClient struct {
	t         testing.TB
	raw       net.Conn
	transport io.ReadWriter
	psk       []byte
	reader    *referenceReader
	writer    *referenceWriter
}

const clientDeadline = 5 * time.Second

func dialSnell(t testing.TB, server *Server, psk, obfs string) *snellClient {
	t.Helper()
	raw, err := net.Dial("tcp", server.Addr().String())
	if err != nil {
		t.Fatalf("dial snell server: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return newSnellClient(t, raw, psk, obfs)
}

func newSnellClient(t testing.TB, raw net.Conn, psk, obfs string) *snellClient {
	t.Helper()
	_ = raw.SetDeadline(time.Now().Add(clientDeadline))
	client := &snellClient{t: t, raw: raw, transport: raw, psk: []byte(psk)}
	switch obfs {
	case ObfsHTTP:
		client.transport = &httpObfsClient{conn: raw, reader: bufio.NewReader(raw), host: "obfs.test", firstRequest: true, firstReply: true}
	case ObfsTLS:
		client.transport = &tlsObfsClient{conn: raw, reader: bufio.NewReader(raw), server: "obfs.test", firstRequest: true, firstReply: true}
	}
	client.writer = newReferenceWriter(t, client.transport, client.psk)
	return client
}

func (c *snellClient) Write(b []byte) (int, error) { return c.writer.Write(b) }

// Read maps the server's zero chunk to io.EOF, like mihomo's pooled connection.
func (c *snellClient) Read(b []byte) (int, error) {
	if c.reader == nil {
		salt := make([]byte, 16)
		if _, err := io.ReadFull(c.transport, salt); err != nil {
			return 0, err
		}
		c.reader = &referenceReader{src: c.transport, aead: referenceAEAD(c.t, c.psk, salt)}
	}
	n, err := c.reader.Read(b)
	if errors.Is(err, errReferenceZeroChunk) {
		err = io.EOF
	}
	return n, err
}

func (c *snellClient) halfClose() {
	c.t.Helper()
	if err := c.writer.writeFrame(nil); err != nil {
		c.t.Fatalf("write zero chunk: %v", err)
	}
}

func (c *snellClient) writeConnect(host string, port uint16, reuse bool) {
	c.t.Helper()
	command := byte(1)
	if reuse {
		command = 5
	}
	header := []byte{1, command, 0, byte(len(host))}
	header = append(header, host...)
	header = binary.BigEndian.AppendUint16(header, port)
	if _, err := c.Write(header); err != nil {
		c.t.Fatalf("write connect header: %v", err)
	}
}

func (c *snellClient) writeConnectTo(target string, reuse bool) {
	c.t.Helper()
	addr := netip.MustParseAddrPort(target)
	c.writeConnect(addr.Addr().String(), addr.Port(), reuse)
}

func (c *snellClient) writeUDPHeader() {
	c.t.Helper()
	if _, err := c.Write([]byte{1, 6, 0}); err != nil {
		c.t.Fatalf("write UDP header: %v", err)
	}
}

func (c *snellClient) readReply() error {
	var buffer [1]byte
	if _, err := io.ReadFull(c, buffer[:]); err != nil {
		return err
	}
	if buffer[0] == 0 {
		return nil
	}
	if buffer[0] != 2 {
		return fmt.Errorf("reference client: command %d not supported", buffer[0])
	}
	var head [2]byte
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return err
	}
	message := make([]byte, head[1])
	if _, err := io.ReadFull(c, message); err != nil {
		return err
	}
	return &serverRefusal{code: head[0], message: string(message)}
}

func (c *snellClient) mustTunnel() {
	c.t.Helper()
	if err := c.readReply(); err != nil {
		c.t.Fatalf("server did not open the tunnel: %v", err)
	}
}

func (c *snellClient) writePacket(target netip.AddrPort, payload []byte) {
	c.t.Helper()
	packet := []byte{1, 0, 4}
	if target.Addr().Is6() {
		packet[2] = 6
	}
	packet = append(packet, target.Addr().AsSlice()...)
	packet = binary.BigEndian.AppendUint16(packet, target.Port())
	packet = append(packet, payload...)
	if err := c.writer.writeFrame(packet); err != nil {
		c.t.Fatalf("write UDP packet: %v", err)
	}
}

func (c *snellClient) readPacket() (netip.AddrPort, []byte, error) {
	buf := make([]byte, 65535)
	n, err := c.Read(buf)
	if err != nil {
		return netip.AddrPort{}, nil, err
	}
	ipSize := 0
	switch buf[0] {
	case 4:
		ipSize = 4
	case 6:
		ipSize = 16
	default:
		return netip.AddrPort{}, nil, errors.New("reference client: ip version invalid")
	}
	if n < 1+ipSize+2 {
		return netip.AddrPort{}, nil, errors.New("reference client: insufficient UDP length")
	}
	ip, _ := netip.AddrFromSlice(buf[1 : 1+ipSize])
	port := binary.BigEndian.Uint16(buf[1+ipSize:])
	return netip.AddrPortFrom(ip, port), buf[1+ipSize+2 : n], nil
}
