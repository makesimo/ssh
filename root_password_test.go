package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRootPasswordConfigAndInjection(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	source := &net.TCPAddr{IP: net.ParseIP("127.0.0.1")}

	// 1. 默认与登录密码一致：直接解析出登录密码
	pw, err := f.store.resolveRootPassword(ctx, f.input.ID, "")
	if err != nil {
		t.Fatalf("默认回退登录密码失败：%v", err)
	}
	if pw != f.input.TargetPassword {
		t.Fatalf("期望回退为登录密码 %q，实际 %q", f.input.TargetPassword, pw)
	}

	// 2. 配置独立的 root 密码；Target JSON 仅暴露标志，不泄露明文
	target, err := f.store.Get(ctx, f.input.ID)
	if err != nil {
		t.Fatal(err)
	}
	update := PutInput{Target: target, RootPassword: "custom-root-secret-99"}
	update.RootPasswordMode = "custom"
	if _, err := f.store.PutTarget(ctx, update); err != nil {
		t.Fatalf("保存独立 root 密码失败：%v", err)
	}
	updated, err := f.store.Get(ctx, f.input.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.RootPasswordMode != "custom" || !updated.HasRootPassword {
		t.Fatalf("独立 root 密码元数据异常：%+v", updated)
	}
	raw, _ := json.Marshal(updated)
	if strings.Contains(string(raw), "custom-root-secret-99") {
		t.Fatal("Target JSON 不得包含 root 密码明文")
	}
	pw, err = f.store.resolveRootPassword(ctx, f.input.ID, "")
	if err != nil || pw != "custom-root-secret-99" {
		t.Fatalf("独立 root 密码解析异常：%q %v", pw, err)
	}

	// 3. 编辑时留空 root_password 应保留原密码
	keep := PutInput{Target: updated}
	keep.Name = "Updated Name"
	if _, err := f.store.PutTarget(ctx, keep); err != nil {
		t.Fatalf("留空保留 root 密码失败：%v", err)
	}
	pw, err = f.store.resolveRootPassword(ctx, f.input.ID, "")
	if err != nil || pw != "custom-root-secret-99" {
		t.Fatalf("留空更新后 root 密码丢失：%q %v", pw, err)
	}

	// 4. 终端 InjectRootPassword 应直接写入密码并回车
	var out syncBuffer
	term, err := f.store.OpenTerminal(ctx, f.input.ID, source, &out)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	if err := term.InjectRootPassword(ctx); err != nil {
		t.Fatalf("终端注入 root 密码失败：%v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "custom-root-secret-99") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "custom-root-secret-99") {
		t.Fatalf("终端未收到注入的 root 密码，输出：%q", out.String())
	}

	// 5. 切回 same_as_login 应清除独立 root 密码并回退到登录密码
	updated, _ = f.store.Get(ctx, f.input.ID)
	revert := PutInput{Target: updated}
	revert.RootPasswordMode = "same_as_login"
	if _, err := f.store.PutTarget(ctx, revert); err != nil {
		t.Fatalf("切回 same_as_login 失败：%v", err)
	}
	reverted, _ := f.store.Get(ctx, f.input.ID)
	if reverted.RootPasswordMode != "same_as_login" || reverted.HasRootPassword {
		t.Fatalf("切回后元数据异常：%+v", reverted)
	}
	pw, err = f.store.resolveRootPassword(ctx, f.input.ID, "")
	if err != nil || pw != f.input.TargetPassword {
		t.Fatalf("切回后应回退登录密码，实际：%q %v", pw, err)
	}
}
