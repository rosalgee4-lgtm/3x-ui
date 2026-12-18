// Package naive serves NaiveProxy inbounds in-process: an HTTPS CONNECT proxy with Basic
// proxy authentication and NaiveProxy's padding, for naiveproxy and sing-box naive clients.
package naive

import (
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func init() {
	tuic.RegisterDriver(model.Naive, tuic.Driver{
		Fingerprint: fingerprint,
		NewServer: func(inst tuic.Instance, relay *tuic.SocksRelay) (tuic.RelayServer, error) {
			return NewServer(inst, relay)
		},
	})
}

func fingerprint(inst tuic.Instance) string {
	return relaysrv.SecurityFingerprint(inst.StreamSettings)
}
