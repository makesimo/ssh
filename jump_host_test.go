package gateway

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestTargetRemarkAndJumpHostDialProbeDiagnosticsAndRevocation(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Add a second mock SSH backend as the final destination behind the jump host ("test").
	destAddr, destSigner, destAuthCount := startBackend(t)
	destHost, destPortText, _ := net.SplitHostPort(destAddr.String())
	destPort, _ := strconv.Atoi(destPortText)
	destFP := ssh.FingerprintSHA256(destSigner.PublicKey())

	// Add a third mock SSH backend for 2-hop chaining: test -> hop2 -> dest2.
	dest2Addr, dest2Signer, _ := startBackend(t)
	dest2Host, dest2PortText, _ := net.SplitHostPort(dest2Addr.String())
	dest2Port, _ := strconv.Atoi(dest2PortText)
	dest2FP := ssh.FingerprintSHA256(dest2Signer.PublicKey())

	// 1. Fingerprint probe through jump host.
	probeRes := f.request(t, "POST", "/api/probe", map[string]any{
		"host":           destHost,
		"port":           destPort,
		"jump_target_id": "test",
	}, nil)
	if probeRes.StatusCode != 200 {
		t.Fatalf("通过中转连接读取指纹失败：%d", probeRes.StatusCode)
	}
	var probeBody map[string]string
	json.NewDecoder(probeRes.Body).Decode(&probeBody)
	if probeBody["fingerprint"] != destFP {
		t.Fatalf("指纹不匹配：%q != %q", probeBody["fingerprint"], destFP)
	}

	// 2. Create destination target referencing "test" as jump_target_id, with remark.
	destInput := PutInput{
		Target: Target{
			ID:              "private-app",
			Name:            "内网应用机",
			Remark:          "  华东核心业务机房 B03  ",
			JumpTargetID:    "test",
			Host:            destHost,
			Port:            destPort,
			User:            "target-user",
			AuthType:        "password",
			HostFingerprint: destFP,
			RelayUser:       "relay-private-app",
			AllowedSources:  []string{"127.0.0.1"},
			SourceMode:      "private",
			Enabled:         true,
		},
		TargetPassword: "target-secret-value",
		RelayPassword:  "private-relay-pass-1234",
	}
	res := f.request(t, "POST", "/api/targets", destInput, nil)
	if res.StatusCode != 200 {
		t.Fatalf("创建带中转连接的机器失败：%d", res.StatusCode)
	}
	saved, err := f.store.Get(context.Background(), "private-app")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Remark != "华东核心业务机房 B03" || saved.JumpTargetID != "test" {
		t.Fatalf("备注或中转连接未正确保存：%+v", saved)
	}

	// 3. Search matches remark.
	searchRes := f.request(t, "GET", "/api/targets?q=B03", nil, nil)
	var page struct {
		Items []Target `json:"items"`
		Total int      `json:"total"`
	}
	json.NewDecoder(searchRes.Body).Decode(&page)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != "private-app" {
		t.Fatalf("按备注搜索失败：%+v", page)
	}

	// 4. Direct dial via Store.CheckTarget and SSH relay works through jump host.
	if err := f.store.CheckTarget(context.Background(), "private-app"); err != nil {
		t.Fatalf("通过中转连接测试目标失败：%v", err)
	}
	if destAuthCount.Load() == 0 {
		t.Fatal("未实际认证最终目标机器")
	}

	// 5. Two-hop jump chain: test -> private-app -> deep-node.
	deepInput := destInput
	deepInput.ID = "deep-node"
	deepInput.Name = "二跳内网机"
	deepInput.Remark = "经两跳访问"
	deepInput.JumpTargetID = "private-app"
	deepInput.Host = dest2Host
	deepInput.Port = dest2Port
	deepInput.HostFingerprint = dest2FP
	deepInput.RelayUser = "relay-deep-node"
	if res := f.request(t, "POST", "/api/targets", deepInput, nil); res.StatusCode != 200 {
		t.Fatalf("创建二跳目标失败：%d", res.StatusCode)
	}
	if err := f.store.CheckTarget(context.Background(), "deep-node"); err != nil {
		t.Fatalf("二跳中转连接失败：%v", err)
	}

	// 6. Diagnostics through jump host succeeds end-to-end.
	diagRes := f.request(t, "POST", "/api/targets/private-app/diagnostics", map[string]string{"connection": "server:default"}, nil)
	if diagRes.StatusCode != 202 {
		t.Fatalf("启动诊断失败：%d", diagRes.StatusCode)
	}
	var diagStart map[string]string
	json.NewDecoder(diagRes.Body).Decode(&diagStart)
	var report DiagnosticReport
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r := f.request(t, "GET", "/api/diagnostics/"+diagStart["id"], nil, nil)
		json.NewDecoder(r.Body).Decode(&report)
		if report.Done {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !report.Done {
		t.Fatal("诊断未完成")
	}
	for _, step := range report.Steps {
		if step.Status != "passed" {
			t.Fatalf("中转连接诊断步骤失败：%+v", report.Steps)
		}
	}

	// 7. Cycle detection, self-reference, invalid/missing jump host, and long remark validation.
	testTarget, _ := f.store.Get(context.Background(), "test")
	cycleIn := PutInput{Target: testTarget}
	cycleIn.JumpTargetID = "deep-node"
	if r := f.request(t, "PUT", "/api/targets/test", cycleIn, nil); r.StatusCode != 400 {
		t.Fatalf("循环中转连接未被拒绝：%d", r.StatusCode)
	}
	selfIn := PutInput{Target: testTarget}
	selfIn.JumpTargetID = "test"
	if r := f.request(t, "PUT", "/api/targets/test", selfIn, nil); r.StatusCode != 400 {
		t.Fatalf("自引用中转连接未被拒绝：%d", r.StatusCode)
	}
	missingIn := PutInput{Target: testTarget}
	missingIn.JumpTargetID = "no-such-target"
	if r := f.request(t, "PUT", "/api/targets/test", missingIn, nil); r.StatusCode != 400 {
		t.Fatalf("不存在的中转连接未被拒绝：%d", r.StatusCode)
	}
	longRemarkIn := PutInput{Target: testTarget}
	longRemarkIn.Remark = strings.Repeat("a", 2001)
	if r := f.request(t, "PUT", "/api/targets/test", longRemarkIn, nil); r.StatusCode != 400 {
		t.Fatalf("超长备注未被拒绝：%d", r.StatusCode)
	}

	// 8. Deletion protection: cannot delete "test" while "private-app" references it.
	if r := f.request(t, "DELETE", "/api/targets/test", nil, nil); r.StatusCode != 409 {
		t.Fatalf("被用作中转连接的机器应禁止删除，实际状态码：%d", r.StatusCode)
	}

	// 9. Active connection revocation: disabling jump host causes Server.unchanged to return false.
	selected, err := f.store.connectionRecord(context.Background(), "private-app", "")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(f.store, nil)
	src := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}
	if !srv.unchanged(context.Background(), selected, src) {
		t.Fatal("未修改中转连接前 unchanged 应返回 true")
	}
	disableJump := PutInput{Target: testTarget}
	disableJump.Enabled = false
	if r := f.request(t, "PUT", "/api/targets/test", disableJump, nil); r.StatusCode != 200 {
		t.Fatalf("禁用中转连接失败：%d", r.StatusCode)
	}
	if srv.unchanged(context.Background(), selected, src) {
		t.Fatal("禁用中转连接后 unchanged 应返回 false 以断开活动连接")
	}
	if err := f.store.CheckTarget(context.Background(), "private-app"); err == nil {
		t.Fatal("禁用中转连接后新连接应失败")
	}
}
