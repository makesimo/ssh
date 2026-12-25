package gateway

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"
)

func TestHardwareParser(t *testing.T) {
	in := "Linux\n__GW_HOST__\nnode-1\n__GW_ARCH__\naarch64\n__GW_KERNEL__\n6.8\n__GW_OS__\nPRETTY_NAME=\"示例 Linux\"\n__GW_CPU__\nprocessor : 0\nProcessor : ARMv8\nprocessor : 1\n__GW_MEMORY__\nMemTotal: 1048576 kB\n__GW_PRODUCT__\nVirtual Machine\n__GW_END__\n"
	info := parseHardware(in)
	if info.OS != "示例 Linux" || info.CPUModel != "ARMv8" || info.LogicalCPUs != 2 || info.MemoryTotal != 1<<30 || info.Architecture != "aarch64" || info.Hostname != "node-1" || info.Product != "Virtual Machine" {
		t.Fatalf("硬件解析错误：%+v", info)
	}
	missing := parseHardware("Linux\n__GW_CPU__\nprocessor : not-a-number\n__GW_MEMORY__\nMemTotal: invalid\n")
	if missing.LogicalCPUs != 0 || missing.MemoryTotal != 0 || missing.CPUModel != "" {
		t.Fatal("缺失字段不能伪造为有效信息")
	}
	var output hardwareOutput
	if _, err := output.Write([]byte(strings.Repeat("a", (2<<20)+1))); err == nil {
		t.Fatal("未限制硬件输出大小")
	}
}
func TestHardwareEndpointAuthorization(t *testing.T) {
	f := newWebFixture(t)
	if r := f.request(t, "GET", "/api/targets/test/hardware", nil, nil); r.StatusCode != 401 {
		t.Fatal("硬件接口绕过登录")
	}
	f.login(t)
	r := f.request(t, "GET", "/api/targets/test/hardware", nil, nil)
	var info hardwareInfo
	json.NewDecoder(r.Body).Decode(&info)
	if r.StatusCode != 200 || info.CPUModel != "Fixture CPU" || info.LogicalCPUs != 2 || info.MemoryTotal != 16<<30 || info.DiskTotal != 100<<30 {
		t.Fatalf("硬件接口错误：%d %+v", r.StatusCode, info)
	}
	in := f.input
	in.AllowedSources = []string{"192.0.2.1"}
	if _, err := f.store.Put(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if r := f.request(t, "GET", "/api/targets/test/hardware", nil, nil); r.StatusCode != 403 {
		t.Fatal("硬件接口绕过来源规则")
	}
}

func TestDirectoryLinksRemainBrowsable(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	root := machineFile(t, f, map[string]string{"op": "list"}, 200)["path"].(string)
	dir := path.Join(root, "folder")
	if err := os.Mkdir(localSFTPFixturePath(dir), 0700); err != nil {
		t.Fatal(err)
	}
	link := path.Join(root, "linked-folder")
	if err := os.Symlink(localSFTPFixturePath(dir), localSFTPFixturePath(link)); err != nil {
		t.Skip(err)
	}
	response := f.request(t, "POST", "/api/targets/test/files", map[string]string{"op": "list", "path": root}, nil)
	var listing struct {
		Entries []fileEntry `json:"entries"`
	}
	json.NewDecoder(response.Body).Decode(&listing)
	found := false
	for _, entry := range listing.Entries {
		if entry.Path == link {
			found = entry.Kind == "directory" && entry.Link
		}
	}
	if !found {
		t.Fatal("目录符号链接未识别为可展开目录")
	}
	machineFile(t, f, map[string]string{"op": "list", "path": link}, 200)
	machineFile(t, f, map[string]string{"op": "delete", "path": link}, 200)
	if _, err := os.Stat(localSFTPFixturePath(dir)); err != nil {
		t.Fatal("删除符号链接误删了目标目录")
	}
}

func TestHardwareDiskCapacity(t *testing.T) {
	for _, tc := range []struct {
		row  string
		want uint64
	}{
		{"/dev/root 104857600 42 99 42% /", 100 << 30},
		{"/dev/root invalid 42 99 42% /", 0},
		{"/dev/root 18446744073709551615 42 99 42% /", 0},
		{"/dev/root 104857600 42 99 42% /data", 0},
		{"", 0},
	} {
		if got := parseHardware("Linux\n__GW_DISK__\nFilesystem 1024-blocks Used Available Capacity Mounted on\n" + tc.row).DiskTotal; got != tc.want {
			t.Fatalf("容量解析错误: %q: %d != %d", tc.row, got, tc.want)
		}
	}
}

func TestWindowsHardwareAndResourceParsers(t *testing.T) {
	hw := parseHardware("Windows\r\n__GW_HOST__\r\nWIN-SRV-01\r\n__GW_ARCH__\r\nAMD64\r\n__GW_KERNEL__\r\n10.0.20348\r\n__GW_WIN_OS__\r\nMicrosoft Windows Server 2022\r\n__GW_WIN_CPU_MODEL__\r\nIntel Xeon\r\n__GW_WIN_CPU_COUNT__\r\n4\r\n__GW_WIN_MEMORY__\r\n17179869184\r\n__GW_WIN_DISK__\r\n107374182400\r\n__GW_PRODUCT__\r\nVMware Virtual Platform\r\n__GW_END__\r\n")
	if hw.Hostname != "WIN-SRV-01" || hw.OS != "Microsoft Windows Server 2022" || hw.Kernel != "10.0.20348" || hw.Architecture != "AMD64" || hw.CPUModel != "Intel Xeon" || hw.LogicalCPUs != 4 || hw.MemoryTotal != 16<<30 || hw.DiskTotal != 100<<30 || hw.Product != "VMware Virtual Platform" {
		t.Fatalf("Windows 硬件解析错误：%+v", hw)
	}
	sample, err := parseWindowsResources("Windows\r\nCPU 134000000000000000 67000000000000000\r\nMEM 16777216 10485760\r\nDISK 200000000000 116000000000\r\n")
	if err != nil {
		t.Fatalf("Windows 资源解析失败：%v", err)
	}
	if !sample.CPUReady || sample.Total != 13400000000000 || sample.Idle != 6700000000000 || !sample.MemoryReady || sample.MemoryTotal != 16<<30 || sample.MemoryAvailable != 10<<30 || !sample.DiskReady || sample.DiskUsage < 41.9 || sample.DiskUsage > 42.1 {
		t.Fatalf("Windows 资源解析结果异常：%+v", sample)
	}
	if _, err := parseWindowsResources("Linux\n"); err == nil {
		t.Fatal("非 Windows 资源输出应返回错误")
	}
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`C:\Users\Admin`, "/C:/Users/Admin"},
		{"D:/work/logs/", "/D:/work/logs"},
		{"C:", "/C:"},
	} {
		got, home, err := cleanLocatePath(tc.in)
		if err != nil || home || got != tc.want {
			t.Fatalf("Windows 路径规范化错误 %q: got=%q home=%v err=%v", tc.in, got, home, err)
		}
	}
}

func TestWindowsTargetHardwareAndResourcesEndpoints(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	in := f.input
	in.OSType = "windows"
	if _, err := f.store.Put(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	r := f.request(t, "GET", "/api/targets/test/hardware", nil, nil)
	var hw hardwareInfo
	json.NewDecoder(r.Body).Decode(&hw)
	if r.StatusCode != 200 || hw.Hostname != "WIN-FIXTURE" || hw.OS != "Microsoft Windows 11 Pro" || hw.CPUModel != "Fixture Win CPU" || hw.LogicalCPUs != 8 || hw.MemoryTotal != 32<<30 || hw.DiskTotal != 200<<30 {
		t.Fatalf("Windows 硬件接口错误：%d %+v", r.StatusCode, hw)
	}
	res := f.request(t, "GET", "/api/targets/test/resources", nil, nil)
	var sample resourceSample
	json.NewDecoder(res.Body).Decode(&sample)
	if res.StatusCode != 200 || !sample.CPUReady || !sample.MemoryReady || sample.MemoryTotal != 16<<30 || !sample.DiskReady || sample.DiskUsage < 41.9 || sample.DiskUsage > 42.1 {
		t.Fatalf("Windows 资源接口错误：%d %+v", res.StatusCode, sample)
	}
	rootList := f.request(t, "POST", "/api/targets/test/files", map[string]string{"op": "list", "path": "/"}, nil)
	var listing struct {
		Path    string      `json:"path"`
		Entries []fileEntry `json:"entries"`
	}
	json.NewDecoder(rootList.Body).Decode(&listing)
	if rootList.StatusCode != 200 || listing.Path != "/" || len(listing.Entries) != 3 || listing.Entries[0].Path != "/C:" || listing.Entries[1].Path != "/D:" || listing.Entries[2].Path != "/E:" {
		t.Fatalf("Windows 根目录应列出全部盘符：%d %+v", rootList.StatusCode, listing)
	}
	if del := f.request(t, "POST", "/api/targets/test/files", map[string]string{"op": "delete", "path": "/C:"}, nil); del.StatusCode != 400 {
		t.Fatalf("不应允许删除 Windows 盘符根目录：%d", del.StatusCode)
	}
}

func TestTargetListIncludesCachedHardwareAndHasNote(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// 采集一次硬件信息并写入看板
	if r := f.request(t, "GET", "/api/targets/test/hardware", nil, nil); r.StatusCode != 200 {
		t.Fatalf("硬件接口失败：%d", r.StatusCode)
	}
	noteRead := f.request(t, "POST", "/api/targets/test/notes", map[string]string{"op": "read"}, nil)
	var readResp struct {
		Version string `json:"version"`
	}
	json.NewDecoder(noteRead.Body).Decode(&readResp)
	if r := f.request(t, "POST", "/api/targets/test/notes", map[string]string{"op": "write", "content": "Card(\"ok\", [])", "version": readResp.Version}, nil); r.StatusCode != 200 {
		t.Fatalf("写入看板失败：%d", r.StatusCode)
	}

	// 编辑目标配置不应清空已缓存的硬件信息和看板标记
	in := f.input
	in.Remark = "updated"
	in.Revision = 1
	if _, err := f.store.Put(context.Background(), in); err != nil {
		t.Fatal(err)
	}

	res := f.request(t, "GET", "/api/targets", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("列表接口失败：%d", res.StatusCode)
	}
	var page struct {
		Items []Target `json:"items"`
	}
	if err := json.NewDecoder(res.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("期望 1 条目标，实际 %d", len(page.Items))
	}
	got := page.Items[0]
	if !got.HasNote {
		t.Fatalf("期望 has_note=true，实际 false")
	}
	if got.Hardware == nil || got.Hardware.OS != "测试 Linux 1.0" || got.Hardware.Architecture != "x86_64" || got.Hardware.LogicalCPUs != 2 || got.Hardware.MemoryTotal != 16<<30 || got.Hardware.DiskTotal != 100<<30 {
		t.Fatalf("期望缓存的硬件摘要一致，实际 %+v", got.Hardware)
	}
}
