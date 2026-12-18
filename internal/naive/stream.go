package naive

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// openStream answers the CONNECT and returns the tunnel's client side, padded when asked for.
// The handler must call leaveHandler before it returns.
func openStream(writer http.ResponseWriter, request *http.Request) (stream io.ReadWriteCloser, leaveHandler func(), err error) {
	padded := request.Header.Get(paddingHeaderName) != ""
	if request.ProtoMajor == 1 {
		stream, err = hijackStream(writer, padded)
		return stream, func() {}, err
	}
	controller := http.NewResponseController(writer)
	if padded {
		writer.Header().Set(paddingHeaderName, paddingHeaderValue())
	}
	writer.WriteHeader(http.StatusOK)
	if err := controller.Flush(); err != nil {
		return nil, nil, fmt.Errorf("flush CONNECT response: %w", err)
	}
	multiplexed := &http2Stream{
		reader:     request.Body,
		writer:     flushingWriter{writer: writer, controller: controller},
		body:       request.Body,
		controller: controller,
	}
	if padded {
		multiplexed.reader, multiplexed.writer = newPaddedReader(multiplexed.reader), newPaddedWriter(multiplexed.writer)
	}
	return multiplexed, multiplexed.leaveHandler, nil
}

// hijackStream writes the reply itself: net/http would mark a flushed 200 as chunked.
func hijackStream(writer http.ResponseWriter, padded bool) (io.ReadWriteCloser, error) {
	conn, buffered, err := http.NewResponseController(writer).Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack CONNECT connection: %w", err)
	}
	reply := "HTTP/1.1 200 OK\r\n"
	if padded {
		reply += paddingHeaderName + ": " + paddingHeaderValue() + "\r\n"
	}
	if _, err := io.WriteString(conn, reply+"\r\n"); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT response: %w", err)
	}
	// A client may send payload right behind its request; net/http has already read that.
	sentEarly, _ := buffered.Reader.Peek(buffered.Reader.Buffered())
	stream := &hijackedStream{
		Conn:   conn,
		reader: io.MultiReader(bytes.NewReader(bytes.Clone(sentEarly)), conn),
		writer: conn,
	}
	if padded {
		stream.reader, stream.writer = newPaddedReader(stream.reader), newPaddedWriter(stream.writer)
	}
	return stream, nil
}

// http2Stream is one CONNECT stream: the request body carries upload, the response download.
type http2Stream struct {
	reader     io.Reader
	writer     io.Writer
	body       io.Closer
	controller *http.ResponseController

	mu       sync.Mutex
	finished bool
	// net/http forbids touching the ResponseWriter once the handler has returned.
	handlerReturned bool
}

func (s *http2Stream) Read(p []byte) (int, error)  { return s.reader.Read(p) }
func (s *http2Stream) Write(p []byte) (int, error) { return s.writer.Write(p) }

func (s *http2Stream) SetReadDeadline(deadline time.Time) error {
	return s.controller.SetReadDeadline(deadline)
}

// CloseWrite ends the upload too: net/http sends END_STREAM only once the handler
// returns, and a client waiting for the end of the download must not wait for that.
func (s *http2Stream) CloseWrite() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = true
	return s.body.Close()
}

// Close resets a stream that did not finish, which also unblocks a write stalled on flow
// control. The relay's context watcher may call it after the handler is gone.
func (s *http2Stream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handlerReturned {
		return nil
	}
	err := s.body.Close()
	if !s.finished {
		_ = s.controller.SetWriteDeadline(time.Unix(1, 0))
	}
	return err
}

func (s *http2Stream) leaveHandler() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerReturned = true
}

type flushingWriter struct {
	writer     io.Writer
	controller *http.ResponseController
}

func (w flushingWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if err != nil {
		return n, err
	}
	return n, w.controller.Flush()
}

// hijackedStream is an HTTP/1.1 CONNECT: the whole TLS connection becomes the tunnel.
type hijackedStream struct {
	net.Conn
	reader io.Reader
	writer io.Writer
}

func (s *hijackedStream) Read(p []byte) (int, error)  { return s.reader.Read(p) }
func (s *hijackedStream) Write(p []byte) (int, error) { return s.writer.Write(p) }

func (s *hijackedStream) CloseWrite() error {
	if halfCloser, ok := s.Conn.(interface{ CloseWrite() error }); ok {
		return halfCloser.CloseWrite()
	}
	return s.Close()
}
