package juicity

import (
	"encoding/binary"
	"io"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	networkTCP byte = 1
	networkUDP byte = 3
)

// Unlike spec_en.md's 0/1/2 table, the reference client uses SOCKS address types (1/3/4).
// UDP sends the network once, then a separate SOCKS address on every datagram.
func readHeader(r io.Reader) (byte, *tuic.Address, error) {
	var network [1]byte
	if _, err := io.ReadFull(r, network[:]); err != nil {
		return 0, nil, err
	}
	if network[0] != networkTCP && network[0] != networkUDP {
		return 0, nil, tuic.ErrInvalidCmd
	}
	target, err := relaysrv.ReadSocksAddr(r)
	return network[0], target, err
}

func readDatagram(r io.Reader, buf []byte) (*tuic.Address, []byte, error) {
	target, err := relaysrv.ReadSocksAddr(r)
	if err != nil {
		return nil, nil, err
	}
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, nil, err
	}
	n := int(binary.BigEndian.Uint16(size[:]))
	if n > cap(buf) {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	_, err = io.ReadFull(r, buf)
	return target, buf, err
}

func appendDatagram(buf []byte, source *tuic.Address, payload []byte) []byte {
	buf = relaysrv.AppendSocksAddr(buf, source)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(payload)))
	return append(buf, payload...)
}
