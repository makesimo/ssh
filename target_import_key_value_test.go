package gateway

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestImportKeyValueFields(t *testing.T) {
	for _, tc := range []struct {
		name, text, title, password string
		port                        int
	}{
		{"compact", `host=192.0.2.10 port=22 user=deploy authType=password password=fictional!s.#$=;&() title=演示服务器`, "演示服务器", "fictional!s.#$=;&()", 22},
		{"quoted", `title="Demo server" password="fictional password !#$=;" user=deploy port=2222 host=192.0.2.10`, "Demo server", "fictional password !#$=;", 2222},
		{"single quotes", `host=192.0.2.10 user=deploy password='fictional password' title='Demo server'`, "Demo server", "fictional password", 22},
		{"literal backslashes", `host=192.0.2.10 user=deploy password=fictional\path\\end title=Demo`, "Demo", `fictional\path\\end`, 22},
		{"embedded quotes", `host=192.0.2.10 user=deploy password=fictional'"pass title=Demo`, "Demo", `fictional'"pass`, 22},
		{"quoted escapes", `host=192.0.2.10 user=deploy password="fictional\path\\end\"quote" title=Demo`, "Demo", `fictional\path\end"quote`, 22},
		{"spacing", `host = 192.0.2.10 user = deploy password = fictional-only title = "Demo server"`, "Demo server", "fictional-only", 22},
		{"aliases", `host=192.0.2.10 user=deploy target_password=fictional-only name=Demo auth_type=password`, "Demo", "fictional-only", 22},
		{"default name", `host=192.0.2.10 user=deploy password=fictional-only`, "192.0.2.10", "fictional-only", 22},
		{"empty password", `host=192.0.2.10 user=deploy password= title=Demo`, "Demo", "", 22},
		{"empty quoted password", `host=192.0.2.10 user=deploy password="" title=Demo`, "Demo", "", 22},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, format := range []string{"key_value", "auto"} {
				rows, err := parseImport(format, tc.text)
				if err != nil || len(rows) != 1 {
					t.Fatalf("parse failed: %v", err)
				}
				in := rows[0].Input
				if in.Host != "192.0.2.10" || in.User != "deploy" || in.Name != tc.title || in.Port != tc.port || in.AuthType != "password" || in.TargetPassword != tc.password {
					t.Fatal("import did not preserve connection fields exactly")
				}
				if !in.Enabled || in.SourceMode != "private" || len(in.AllowedSources) == 0 {
					t.Fatal("missing safe import defaults")
				}
			}
		})
	}
	rows, err := parseImport("auto", "\ufeff# Demo connections\r\n\r\nhost=2001:db8::10 user=deploy title=IPv6 group=\"Core Prod\"\r\nhost=192.0.2.11 user=deploy authType=privateKey title=Key group=Staging\r\n")
	if err != nil || len(rows) != 2 || rows[0].Input.Host != "2001:db8::10" || rows[0].Input.Group != "Core Prod" || rows[1].Input.AuthType != "private_key" || rows[1].Input.Group != "Staging" {
		t.Fatalf("batch parsing failed: %v", err)
	}
}

func TestImportKeyValueRejectsMalformedDataWithoutEchoingCredentials(t *testing.T) {
	const secret = "fictional-secret-do-not-echo"
	for _, suffix := range []string{
		`password="` + secret,
		`password=` + secret + ` title="closed"junk`,
		`password=` + secret + ` unknown=value`,
		`password=` + secret + ` password=duplicate`,
		`password=` + secret + ` target_password=duplicate`,
		`password=` + secret + ` title=Demo name=duplicate`,
		`password=` + secret + ` port=invalid`,
		`password=` + secret + ` port=0`,
		`password=` + secret + ` port=65536`,
		`password=` + secret + ` authType=unsupported`,
		`password=` + secret + ` authType=private_key`,
		`password=` + secret + " title=bad\x00name",
	} {
		_, err := parseImport("key_value", "# Comment\nhost=192.0.2.10 user=deploy "+suffix)
		if err == nil || !strings.Contains(err.Error(), "2") || strings.Contains(err.Error(), secret) {
			t.Fatal("malformed import must report only its line number")
		}
	}
	for _, content := range []string{"", "\n# Only a comment", "user=deploy", strings.Repeat("host=192.0.2.10 user=deploy\n", 201), "host=192.0.2.10 password=" + strings.Repeat("x", 1<<20)} {
		if _, err := parseImport("key_value", content); err == nil {
			t.Fatal("invalid batch accepted")
		}
	}
}

func TestImportAutomaticFormatCompatibility(t *testing.T) {
	for _, content := range []string{
		"Host = office\nHostName=192.0.2.10\nUser deploy\n",
		"Host=office # comment\nHostName=192.0.2.10\nUser deploy\n",
		`{"name":"Demo","host":"192.0.2.10","user":"deploy","port":22}`,
		`[{"name":"Demo","host":"192.0.2.10","user":"deploy","port":22}]`,
	} {
		rows, err := parseImport("auto", content)
		if err != nil || len(rows) != 1 || rows[0].Input.Host != "192.0.2.10" || rows[0].Input.User != "deploy" || len(rows[0].Issues) != 0 {
			t.Fatalf("existing import format changed: %v", err)
		}
	}
}

func TestImportKeyValuePreviewCommitAndErrorPrivacy(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const password = `fictional-only!#$=\pass`
	ctx := context.Background()
	rows, err := s.PreviewImport(ctx, "auto", `host=192.0.2.10 port=22 user=deploy authType=password password=`+password+` title=Demo`)
	if err != nil || len(rows) != 1 || rows[0].Blocked || rows[0].Duplicate {
		t.Fatalf("preview failed: %v", err)
	}
	rows[0].Input.HostFingerprint = testInput(t).HostFingerprint
	ids, err := s.ImportTargets(ctx, []PutInput{rows[0].Input})
	if err != nil || len(ids) != 1 {
		t.Fatalf("commit failed: %v", err)
	}
	record, err := s.get(ctx, "id", ids[0])
	if err != nil {
		t.Fatal(err)
	}
	actual, err := s.decrypt(record)
	if err != nil || actual != password {
		t.Fatal("imported credential did not round-trip")
	}
	duplicate, err := s.PreviewImport(ctx, "key_value", `host=192.0.2.10 user=deploy password=fictional-only`)
	if err != nil || len(duplicate) != 1 || !duplicate[0].Duplicate {
		t.Fatal("duplicate machine was not detected")
	}
	f := newWebFixture(t)
	f.login(t)
	response := f.request(t, "POST", "/api/import/preview", map[string]string{"format": "auto", "content": `host=192.0.2.10 user=deploy password=` + password + ` unknown=value`}, nil)
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 400 || strings.Contains(string(data), password) {
		t.Fatal("invalid import response disclosed submitted credentials")
	}
	var out struct {
		Key string `json:"message_key"`
	}
	if json.Unmarshal(data, &out) != nil || out.Key != "backend.import.keyValueLine" {
		t.Fatal("invalid import error was not localized")
	}
}
