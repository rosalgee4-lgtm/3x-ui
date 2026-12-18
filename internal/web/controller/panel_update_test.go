package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec/nodepb"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
)

// newPanelUpdateTestEngine routes both handlers on a zero-value controller, skipping
// NewServerController's cron/metrics setup; callers set up a DB first (newHostTestDB).
func newPanelUpdateTestEngine() *gin.Engine {
	a := &ServerController{}
	engine := gin.New()
	engine.GET("/panel/api/server/getUpdateStatus", a.getUpdateStatus)
	engine.POST("/panel/api/server/updatePanel", a.updatePanel)
	return engine
}

func doPanelUpdateReq(t *testing.T, engine *gin.Engine, method, path string) hostEnvelope {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: status %d, body=%s", method, path, w.Code, w.Body.String())
	}
	var env hostEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s %s: decode envelope: %v body=%s", method, path, err, w.Body.String())
	}
	return env
}

// TestGetUpdateStatus_NoStatusFileYet exercises the read-only status endpoint
// with no prior update having run: it must report "pending" (not an error),
// since a missing status file is an expected, ordinary state, not a failure.
func TestGetUpdateStatus_NoStatusFileYet(t *testing.T) {
	newHostTestDB(t)
	engine := newPanelUpdateTestEngine()

	env := doPanelUpdateReq(t, engine, http.MethodGet, "/panel/api/server/getUpdateStatus")
	if !env.Success {
		t.Fatalf("getUpdateStatus should always report success=true (it's a best-effort read): msg=%s", env.Msg)
	}
	var status struct {
		RunID string `json:"runId"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(env.Obj, &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.State != "pending" {
		t.Fatalf("State = %q, want %q", status.State, "pending")
	}
}

// TestGetUpdateStatus_RunIdIsAlwaysAString is the regression test for the
// precision bug found in review: RunID is a 19-digit UnixNano timestamp, so
// it must round-trip over the wire as a JSON string, never a bare number -- a
// bare number would silently lose precision in JavaScript past
// Number.MAX_SAFE_INTEGER, breaking every future runId comparison on the
// frontend. Decoding into a Go string field below only succeeds if the wire
// value is actually a JSON string; a bare number there would fail to decode,
// so this test doubles as the wire-format check.
func TestGetUpdateStatus_RunIdIsAlwaysAString(t *testing.T) {
	newHostTestDB(t)
	engine := newPanelUpdateTestEngine()

	statusPath := config.GetUpdateStatusFilePath()
	body := `{"runId":"1735689600123456789","state":"success","exitCode":0,"finishedAt":1735689612}`
	if err := os.WriteFile(statusPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	env := doPanelUpdateReq(t, engine, http.MethodGet, "/panel/api/server/getUpdateStatus")
	var status struct {
		RunID string `json:"runId"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(env.Obj, &status); err != nil {
		t.Fatalf("decode status (would fail here if runId were a bare JSON number instead of a string): %v, body=%s", err, env.Obj)
	}
	if status.RunID != "1735689600123456789" {
		t.Fatalf("RunID = %q, want %q", status.RunID, "1735689600123456789")
	}
	if status.State != "success" {
		t.Fatalf("State = %q, want %q", status.State, "success")
	}
}

// TestUpdatePanel_UnsupportedPlatformReturnsNoRunId covers the one path of
// updatePanel that's safe to exercise in an automated test on any OS/CI
// runner: the runtime.GOOS != "linux" guard. Actually invoking StartUpdate's
// launch logic on Linux would make a real network call and could launch a
// real update.sh process, so that path is deliberately not covered here --
// see the PR description for why.
func TestUpdatePanel_UnsupportedPlatformReturnsNoRunId(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("this test only exercises the non-Linux guard path; on Linux, updatePanel would attempt a real download/exec")
	}
	newHostTestDB(t)
	engine := newPanelUpdateTestEngine()

	env := doPanelUpdateReq(t, engine, http.MethodPost, "/panel/api/server/updatePanel")
	if env.Success {
		t.Fatal("updatePanel on an unsupported platform: success = true, want false")
	}
	if len(env.Obj) != 0 && string(env.Obj) != "null" {
		t.Fatalf("updatePanel error response must not carry an obj/runId: got %s", env.Obj)
	}
}

// Each rejected request must fail before StartUpdate, so on Linux none of these
// reach a real download/exec; a dev request used to launch update.sh for dev-latest.
func TestUpdatePanel_RejectedBeforeLaunch(t *testing.T) {
	devTrue, err := proto.Marshal(&nodepb.UpdatePanelRequest{Dev: proto.Bool(true)})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, contentType, body, wantMsg string
	}{
		{"unparseable dev form value", "application/x-www-form-urlencoded", url.Values{"dev": {"notabool"}}.Encode(), "invalid data"},
		{"dev channel over form", "application/x-www-form-urlencoded", url.Values{"dev": {"true"}}.Encode(), panel.ErrDevChannelRemoved.Error()},
		{"dev channel over protobuf", wirecodec.MediaTypeProtobuf, string(devTrue), panel.ErrDevChannelRemoved.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			newHostTestDB(t)
			engine := gin.New()
			engine.Use(func(c *gin.Context) { c.Set("api_authed", true) })
			engine.POST("/panel/api/server/updatePanel", (&ServerController{}).updatePanel)

			req := httptest.NewRequest(http.MethodPost, "/panel/api/server/updatePanel", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			var env hostEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode envelope: %v body=%s", err, w.Body.String())
			}
			if env.Success || !strings.Contains(env.Msg, tc.wantMsg) {
				t.Fatalf("updatePanel = success %v msg %q, want failure mentioning %q", env.Success, env.Msg, tc.wantMsg)
			}
			if len(env.Obj) != 0 && string(env.Obj) != "null" {
				t.Fatalf("updatePanel error response must not carry an obj/runId: got %s", env.Obj)
			}
		})
	}
}

// setUpdateChannel stays routed for older callers, but may only select stable.
func TestSetUpdateChannel_RefusesDev(t *testing.T) {
	cases := []struct {
		dev         string
		wantSuccess bool
		wantMsg     string
	}{
		{"true", false, panel.ErrDevChannelRemoved.Error()},
		{"false", true, ""},
	}
	for _, tc := range cases {
		t.Run("dev="+tc.dev, func(t *testing.T) {
			newHostTestDB(t)
			engine := gin.New()
			engine.POST("/panel/api/server/setUpdateChannel", (&ServerController{}).setUpdateChannel)

			req := httptest.NewRequest(http.MethodPost, "/panel/api/server/setUpdateChannel", strings.NewReader(url.Values{"dev": {tc.dev}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			var env hostEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode envelope: %v body=%s", err, w.Body.String())
			}
			if env.Success != tc.wantSuccess || !strings.Contains(env.Msg, tc.wantMsg) {
				t.Fatalf("setUpdateChannel = success %v msg %q, want success %v mentioning %q", env.Success, env.Msg, tc.wantSuccess, tc.wantMsg)
			}
			var stored int64
			if err := database.GetDB().Model(&model.Setting{}).Where("key = ? AND value = ?", "devChannelEnable", "true").Count(&stored).Error; err != nil {
				t.Fatal(err)
			}
			if stored != 0 {
				t.Fatal("setUpdateChannel persisted the dev channel")
			}
		})
	}
}
