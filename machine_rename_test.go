package gateway

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"testing"
)

func TestMachineRenameFilesDirectoriesAndLinks(t *testing.T) {
	f := newWebFixture(t)
	machineFile(t, f, map[string]string{"op": "rename", "path": "/missing", "name": "new"}, 401)
	f.login(t)
	root := machineFile(t, f, map[string]string{"op": "list"}, 200)["path"].(string)
	old := path.Join(root, "original.txt")
	newPath := path.Join(root, "中文 ' $; renamed.md")
	machineFile(t, f, map[string]any{"op": "create", "path": old}, 200)
	read := machineFile(t, f, map[string]string{"op": "read", "path": old}, 200)
	machineFile(t, f, map[string]any{"op": "write", "path": old, "content": "keep content", "version": read["version"]}, 200)
	result := machineFile(t, f, map[string]string{"op": "rename", "path": old, "name": path.Base(newPath)}, 200)
	if result["path"] != newPath {
		t.Fatalf("unexpected destination: %v", result["path"])
	}
	machineFile(t, f, map[string]string{"op": "read", "path": old}, 404)
	if got := machineFile(t, f, map[string]string{"op": "read", "path": newPath}, 200); got["content"] != "keep content" {
		t.Fatal("rename changed file contents")
	}
	machineFile(t, f, map[string]any{"op": "create", "path": old}, 200)
	machineFile(t, f, map[string]string{"op": "rename", "path": newPath, "name": path.Base(old)}, 409)
	if got := machineFile(t, f, map[string]string{"op": "read", "path": old}, 200); got["content"] != "" {
		t.Fatal("rename overwrote an existing destination")
	}
	for _, name := range []string{"", ".", "..", "../escape", "nested/name", "bad\x00name"} {
		machineFile(t, f, map[string]string{"op": "rename", "path": old, "name": name}, 400)
	}
	machineFile(t, f, map[string]string{"op": "rename", "path": "/", "name": "root"}, 400)
	machineFile(t, f, map[string]string{"op": "rename", "name": "root"}, 400)
	machineFile(t, f, map[string]string{"op": "rename", "path": old, "name": path.Base(old)}, 200)
	machineFile(t, f, map[string]string{"op": "rename", "path": path.Join(root, "missing"), "name": "new"}, 404)
	dir := path.Join(root, "directory")
	machineFile(t, f, map[string]any{"op": "create", "path": dir, "directory": true}, 200)
	machineFile(t, f, map[string]any{"op": "create", "path": path.Join(dir, "child.txt")}, 200)
	machineFile(t, f, map[string]string{"op": "rename", "path": dir, "name": "new-directory"}, 200)
	machineFile(t, f, map[string]string{"op": "read", "path": path.Join(root, "new-directory/child.txt")}, 200)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep target"), 0600); err != nil {
		t.Fatal(err)
	}
	link := path.Join(root, "link")
	if err := os.Symlink(outside, localSFTPFixturePath(link)); err == nil {
		machineFile(t, f, map[string]string{"op": "rename", "path": link, "name": "renamed-link"}, 200)
		if dest, err := os.Readlink(localSFTPFixturePath(path.Join(root, "renamed-link"))); err != nil || dest != outside {
			t.Fatal("rename did not preserve the symbolic link")
		}
		if data, err := os.ReadFile(keep); err != nil || string(data) != "keep target" {
			t.Fatal("rename changed the symbolic link target")
		}
	} else {
		t.Log("symbolic links unavailable on this platform")
	}
	in := f.input
	in.AllowedSources = []string{"192.0.2.1"}
	if _, err := f.store.Put(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	machineFile(t, f, map[string]string{"op": "rename", "path": old, "name": "denied"}, 403)
	if _, err := os.Stat(localSFTPFixturePath(old)); err != nil {
		t.Fatal("unauthorized rename changed the source")
	}
}
