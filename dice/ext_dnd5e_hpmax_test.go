//nolint:testpackage
package dice

import (
	"strings"
	"testing"

	"Scardice-core/model"
	"Scardice-core/utils/constant"
)

// 未设置 hpmax 时，.st hp+N 不应把正 HP 钳制为 0。
func TestDnd5eModifyHPWithoutHpMaxKeepsPositiveValue(t *testing.T) {
	d, ep, adapter, cleanup := newExecuteNewTestDice(t)
	defer cleanup()

	db := d.DBOperator.GetDataDB(constant.WRITE)
	if err := db.AutoMigrate(&model.AttributesItemModel{}, &model.GroupInfo{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	got := runCmd(t, d, ep, adapter, ".set dnd5e")
	if strings.Contains(got, "错误") || strings.Contains(got, "失败") {
		t.Fatalf(".set dnd5e 失败: %q", got)
	}
	group, ok := d.ImSession.ServiceAtNew.Load("QQ-Group:c7r")
	if !ok || group == nil || group.System != "dnd5e" {
		t.Fatalf("group.System 未切换到 dnd5e: %#v", group)
	}

	if got = runCmd(t, d, ep, adapter, ".st hp:10"); strings.Contains(got, "错误") {
		t.Fatalf(".st hp:10 失败: %q", got)
	}
	if got = runCmd(t, d, ep, adapter, ".st hp+5"); strings.Contains(got, "错误") {
		t.Fatalf(".st hp+5 失败: %q", got)
	}

	got = runCmd(t, d, ep, adapter, ".st show hp")
	if !strings.Contains(got, "hp:15") {
		t.Fatalf("未设置 hpmax 时 hp+5 应保留 15，实际: %q", got)
	}
}
