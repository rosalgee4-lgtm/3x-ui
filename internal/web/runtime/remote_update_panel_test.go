package runtime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec/nodepb"
)

// A node without a channel in the request follows its own stored setting, so an
// older node that once enabled the dev channel would keep chasing dev-latest.
func TestRemoteUpdatePanelPinsStableChannel(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps string
	}{
		{"form", ""},
		{"protobuf", wirecodec.CapProtobuf},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dev *bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(wirecodec.CapsHeader, tc.caps)
				if r.URL.Path == "/panel/api/server/updatePanel" {
					raw, _ := io.ReadAll(r.Body)
					if wirecodec.IsProtobufMediaType(r.Header.Get("Content-Type")) {
						var req nodepb.UpdatePanelRequest
						if err := proto.Unmarshal(raw, &req); err != nil {
							t.Errorf("decode protobuf body: %v", err)
						}
						dev = req.Dev
					} else if form, err := url.ParseQuery(string(raw)); err == nil && form.Has("dev") {
						dev = proto.Bool(form.Get("dev") == "true")
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true}`))
			}))
			t.Cleanup(srv.Close)
			r := NewRemote(nodeForPlainServer(t, srv, "verify", "tok"), nil)
			if _, err := r.do(context.Background(), http.MethodGet, "ping", nil); err != nil {
				t.Fatalf("prime call: %v", err)
			}
			if got, want := r.nodeSupportsProtobuf(), tc.caps != ""; got != want {
				t.Fatalf("nodeSupportsProtobuf = %v, want %v", got, want)
			}

			if err := r.UpdatePanel(context.Background()); err != nil {
				t.Fatalf("UpdatePanel: %v", err)
			}
			if dev == nil || *dev {
				t.Fatalf("node received dev = %v, want an explicit false", dev)
			}
		})
	}
}
