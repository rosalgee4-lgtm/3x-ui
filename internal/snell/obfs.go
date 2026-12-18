// Ported from mihomo (GPL-3.0) transport/simple-obfs http_server.go and tls_server.go, commit 52edebd.
package snell

import (
	"bufio"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// An obfs request arrives before authentication, so its header may not grow unbounded.
	maxObfsRequestHeader = 8 << 10
	tlsRecordPayload     = 1 << 14
	// Record and handshake headers, random, session id, suites and the ticket extension header.
	tlsClientHelloPrefix = 142
	tlsHandshake         = 0x16
	tlsApplicationData   = 0x17
)

var (
	errObfsRequest = errors.New("snell: not a simple-obfs request")

	nginxMinor, nginxPatch = rand.IntN(11), rand.IntN(12)
)

// newObfsServer wraps conn in the server side of simple-obfs; it writes nothing until asked to.
func newObfsServer(conn net.Conn, mode string) io.ReadWriter {
	switch mode {
	case ObfsHTTP:
		limit := &io.LimitedReader{R: conn, N: maxObfsRequestHeader}
		return &httpObfsServer{conn: conn, limit: limit, reader: bufio.NewReader(limit)}
	case ObfsTLS:
		return &tlsObfsServer{conn: conn, reader: bufio.NewReader(conn)}
	default:
		return conn
	}
}

// httpObfsServer strips a WebSocket upgrade request and answers with a 101 before the stream.
type httpObfsServer struct {
	conn     net.Conn
	limit    *io.LimitedReader
	reader   *bufio.Reader
	accepted bool
	replied  bool
}

func (o *httpObfsServer) Read(p []byte) (int, error) {
	if !o.accepted {
		request, err := http.ReadRequest(o.reader)
		if err != nil {
			return 0, fmt.Errorf("snell: http obfs request: %w", err)
		}
		if request.Method != http.MethodGet || !strings.EqualFold(request.Header.Get("Connection"), "Upgrade") {
			return 0, errObfsRequest
		}
		// The body is the start of the stream, so it is read as such and never buffered whole.
		o.limit.N = math.MaxInt64
		o.accepted = true
	}
	return o.reader.Read(p)
}

func (o *httpObfsServer) Write(p []byte) (int, error) {
	if o.replied {
		return o.conn.Write(p)
	}
	o.replied = true
	var accept [16]byte
	_, _ = crand.Read(accept[:])
	response := fmt.Appendf(nil, "HTTP/1.1 101 Switching Protocols\r\n"+
		"Server: nginx/1.%d.%d\r\n"+
		"Date: %s\r\n"+
		"Upgrade: websocket\r\n"+
		"Connection: Upgrade\r\n"+
		"Sec-WebSocket-Accept: %s\r\n"+
		"\r\n",
		nginxMinor, nginxPatch, time.Now().UTC().Format(http.TimeFormat), base64.URLEncoding.EncodeToString(accept[:]))
	if _, err := o.conn.Write(append(response, p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// tlsObfsServer reads the stream from a fake ClientHello's session ticket, then from
// application data records, and answers in a fake ServerHello and records of its own.
type tlsObfsServer struct {
	conn   net.Conn
	reader *bufio.Reader
	// remain is what is left of the current record's payload.
	remain int
	// helloTrailer is the rest of the ClientHello after the ticket, skipped before the next record.
	helloTrailer int
	greeted      bool
	replied      bool
	record       []byte
}

func (o *tlsObfsServer) Read(p []byte) (int, error) {
	for o.remain == 0 {
		if err := o.nextRecord(); err != nil {
			return 0, err
		}
	}
	n, err := o.reader.Read(p[:min(len(p), o.remain)])
	o.remain -= n
	return n, err
}

func (o *tlsObfsServer) nextRecord() error {
	if !o.greeted {
		var hello [tlsClientHelloPrefix]byte
		if _, err := io.ReadFull(o.reader, hello[:]); err != nil {
			return err
		}
		if hello[0] != tlsHandshake || hello[138] != 0x00 || hello[139] != 0x23 {
			return errObfsRequest
		}
		record := int(binary.BigEndian.Uint16(hello[3:5]))
		ticket := int(binary.BigEndian.Uint16(hello[140:142]))
		o.helloTrailer = 5 + record - len(hello) - ticket
		if o.helloTrailer < 0 {
			return errObfsRequest
		}
		o.remain, o.greeted = ticket, true
		return nil
	}
	if _, err := o.reader.Discard(o.helloTrailer); err != nil {
		return err
	}
	o.helloTrailer = 0
	var header [5]byte
	if _, err := io.ReadFull(o.reader, header[:]); err != nil {
		return err
	}
	if header[0] != tlsApplicationData {
		return errObfsRequest
	}
	o.remain = int(binary.BigEndian.Uint16(header[3:5]))
	return nil
}

func (o *tlsObfsServer) Write(p []byte) (int, error) {
	for written := 0; written < len(p); {
		end := min(written+tlsRecordPayload, len(p))
		if err := o.writeRecord(p[written:end]); err != nil {
			return written, err
		}
		written = end
	}
	return len(p), nil
}

func (o *tlsObfsServer) writeRecord(payload []byte) error {
	record := o.record[:0]
	if o.replied {
		record = append(record, tlsApplicationData, 0x03, 0x03)
	} else {
		o.replied = true
		record = appendServerHello(record)
	}
	record = binary.BigEndian.AppendUint16(record, uint16(len(payload)))
	record = append(record, payload...)
	o.record = record
	_, err := o.conn.Write(record)
	return err
}

// appendServerHello ends in the header of the handshake record that carries the first payload.
func appendServerHello(dst []byte) []byte {
	var random [28 + 32]byte
	_, _ = crand.Read(random[:])
	dst = append(dst, tlsHandshake, 0x03, 0x01, 0x00, 91)
	dst = append(dst, 2, 0, 0, 87, 0x03, 0x03)
	dst = binary.BigEndian.AppendUint32(dst, uint32(time.Now().Unix()))
	dst = append(dst, random[:28]...)
	dst = append(dst, 32)
	dst = append(dst, random[28:]...)
	dst = append(dst, 0xcc, 0xa8, 0x00, 0x00, 0x00)
	dst = append(dst, 0xff, 0x01, 0x00, 0x01, 0x00)
	dst = append(dst, 0x00, 0x17, 0x00, 0x00)
	dst = append(dst, 0x00, 0x0b, 0x00, 0x02, 0x01, 0x00)
	dst = append(dst, 0x14, 0x03, 0x03, 0x00, 0x01, 0x01)
	return append(dst, tlsHandshake, 0x03, 0x03)
}
