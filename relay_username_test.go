package gateway

import (
	"context"
	"net"
	"strings"
	"testing"
)

func TestRelayUsernameIncludesMachineAndAccount(t *testing.T) {
	for _, tc := range []struct {
		name         string
		target       Target
		user, prefix string
	}{
		{"identifier", Target{Slug: "singapore-119", Host: "192.0.2.10"}, "test01", "relay-singapore-119-test01-"},
		{"hostname fallback", Target{Host: "Demo.Example.com"}, "root", "relay-demo.example.com-root-"},
		{"IP fallback", Target{Host: "192.0.2.10"}, "deploy", "relay-192.0.2.10-deploy-"},
		{"IPv6 fallback", Target{Host: "2001:db8::10"}, "deploy", "relay-2001-db8--10-deploy-"},
		{"fallback", Target{}, "测试", "relay-machine-user-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := newRelayUser(tc.target, tc.user), newRelayUser(tc.target, tc.user)
			if first == second || !identifier.MatchString(first) || !strings.HasPrefix(first, tc.prefix) || len(first) != len(tc.prefix)+16 {
				t.Fatal("relay username does not identify its machine and account uniquely")
			}
		})
	}
	long := newRelayUser(Target{Slug: strings.Repeat("a", 24)}, strings.Repeat("b", 128))
	if len(long) != 64 || !identifier.MatchString(long) {
		t.Fatal("generated relay username exceeds its identifier limit")
	}
}

func TestMachineIdentifierPersistenceAndExistingRelayCompatibility(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	in := testInput(t)
	in.Slug, in.RelayUser, in.RelayPassword = " Singapore-119 ", "", ""
	created, err := s.PutTarget(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if target.Slug != "singapore-119" || !strings.HasPrefix(created.RelayUser, "relay-singapore-119-") {
		t.Fatal("identifier was not normalized and saved")
	}
	updated := PutInput{Target: target}
	updated.Slug = "singapore-120"
	result, err := s.PutTarget(ctx, updated)
	if err != nil {
		t.Fatal(err)
	}
	if result.RelayUser != created.RelayUser || result.RelayPassword != "" {
		t.Fatal("changing a machine identifier regenerated existing credentials")
	}
	if _, err := s.authenticate(ctx, created.RelayUser, []byte(created.RelayPassword), &net.TCPAddr{IP: net.ParseIP("127.0.0.1")}); err != nil {
		t.Fatal("existing relay credentials stopped authenticating after an identifier change")
	}
	target, err = s.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated.Revision = target.Revision
	for _, slug := range []string{"bad space", "中文标识", "-starts-with-dash", strings.Repeat("a", 25)} {
		updated.Slug = slug
		if _, err := s.PutTarget(ctx, updated); err == nil || !strings.Contains(err.Error(), "英文标识") {
			t.Fatal("invalid machine identifier was accepted")
		}
	}
	stored, err := s.Get(ctx, created.ID)
	if err != nil || stored.Slug != "singapore-120" || stored.RelayUser != created.RelayUser {
		t.Fatal("failed updates modified the saved machine")
	}
	rows, err := s.PreviewImport(ctx, "key_value", "host=192.0.2.10 user=deploy title=Demo slug=import-demo password=fictional-only")
	if err != nil || len(rows) != 1 || rows[0].Input.Slug != "import-demo" {
		t.Fatal("key=value import dropped the machine identifier")
	}
}
