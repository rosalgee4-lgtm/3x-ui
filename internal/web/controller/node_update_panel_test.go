package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// A dev-channel node update used to reach the node, which then failed to download dev-latest.
func TestNodeUpdatePanelRefusesDevChannel(t *testing.T) {
	engine, auth := newAPIAuthTestEngine(t)
	NewNodeController(engine.Group("/panel/api/nodes", auth.checkAPIAuth, auth.enforceTokenScope))
	if err := database.GetDB().Create(&model.ApiToken{Name: "master", Token: crypto.HashTokenSHA256("master"), Enabled: true, Scope: model.ApiScopeAdmin}).Error; err != nil {
		t.Fatal(err)
	}
	previous := runtime.GetManager()
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{}))
	t.Cleanup(func() { runtime.SetManager(previous) })
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"success":true,"msg":"","obj":null}`)
	}))
	t.Cleanup(server.Close)
	u, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(u.Port())
	node := model.Node{Name: "edge", Scheme: "http", Address: u.Hostname(), Port: port, BasePath: "/", ApiToken: "node-secret", Enable: true, Status: "online", AllowPrivateAddress: true}
	if err := database.GetDB().Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"ids":[%d],"dev":true}`, node.Id)
	r := httptest.NewRequest(http.MethodPost, "/panel/api/nodes/updatePanel", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer master")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, r)
	var env hostEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: status=%d body=%q: %v", w.Code, w.Body.String(), err)
	}
	if env.Success || !strings.Contains(env.Msg, panel.ErrDevChannelRemoved.Error()) {
		t.Fatalf("updatePanel dev=true = success %v msg %q, want the removed-channel error", env.Success, env.Msg)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("rejected dev update still reached the node %d time(s)", n)
	}
}
