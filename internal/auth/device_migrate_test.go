package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

// TestOpenMigratesDeviceOnce 验证 Open 首次加载时迁移 Windows 老档案与替换非 Windows 档案并写盘一次，第二次加载不写盘
func TestOpenMigratesDeviceOnce(t *testing.T) {
	dir := t.TempDir()
	winAcc := Account{
		ID: "win@example.com", Email: "win@example.com", Region: "US", Enabled: true, AddedAt: time.Now(),
		Device: antigravity.Device{
			OS: "windows", Arch: "amd64", UserName: "winuser", AppDataDir: `C:\Users\winuser\.gemini\antigravity`,
			TimeZone: "+08:00", InstallationID: "12345678-1234-4123-8123-123456789abc",
		},
	}
	linAcc := Account{
		ID: "lin@example.com", Email: "lin@example.com", Region: "DE", Enabled: true, AddedAt: time.Now(),
		Device: antigravity.Device{
			OS: "linux", Arch: "amd64", UserName: "linuser", AppDataDir: "/home/linuser/.gemini/antigravity",
			TimeZone: "Europe/Berlin", InstallationID: "abcdef01-2345-4678-89ab-cdef01234567",
		},
	}
	tok := oauth2.Token{AccessToken: "a", RefreshToken: "r"}
	for _, acc := range []Account{winAcc, linAcc} {
		if err := writeJSON(filepath.Join(dir, acc.ID, accountFile), &acc); err != nil {
			t.Fatal(err)
		}
		if err := writeJSON(filepath.Join(dir, acc.ID, tokenFile), &tok); err != nil {
			t.Fatal(err)
		}
	}

	// 首次加载迁移并写盘
	store1, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	gotWin, _ := store1.Account("win@example.com")
	if gotWin.Device.UserName != "winuser" || gotWin.Device.TimeZone != "+08:00" || gotWin.Device.InstallationID != winAcc.Device.InstallationID || gotWin.Device.Profile == nil {
		t.Fatalf("migrated windows account unexpected: %+v", gotWin.Device)
	}
	gotLin, _ := store1.Account("lin@example.com")
	if gotLin.Device.OS != "windows" || gotLin.Device.Arch != "amd64" || gotLin.Device.TimeZone != "Europe/Berlin" || gotLin.Device.InstallationID == linAcc.Device.InstallationID {
		t.Fatalf("replaced linux account unexpected: %+v", gotLin.Device)
	}

	// 把磁盘文件 mtime 拨到过去，验证第二次 Open 不再写盘
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, id := range []string{"win@example.com", "lin@example.com"} {
		p := filepath.Join(dir, id, accountFile)
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"win@example.com", "lin@example.com"} {
		info, err := os.Stat(filepath.Join(dir, id, accountFile))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(past) {
			t.Fatalf("%s rewritten on second Open: mtime=%v want=%v", id, info.ModTime(), past)
		}
	}
}
