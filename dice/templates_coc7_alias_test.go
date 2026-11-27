package dice

import "testing"

// 1681 的 coc7 别名只做新增；同时确保 hp上限 不被吃掉，避免覆盖玩家
// 卡里已有的同名自定义字段。
func TestCoc7TemplateAliases1681(t *testing.T) {
	tmpl, err := loadBuiltinTemplate("coc7.yaml")
	if err != nil {
		t.Fatalf("load coc7 template: %v", err)
	}

	cases := map[string]string{
		"科学-化学":    "化学",
		"格斗-斧":     "斧",
		"射击-弓":     "射击:弓",
		"艺术与手艺:表演": "表演",
		"艺术和手艺-表演": "表演",
		"生存-沙漠":    "沙漠",
		"蓝量":       "魔法值",
		"mp上限":     "魔法值上限",
		"魔力值上限":    "魔法值上限",
		"HP上限":     "HP上限",
		"hp上限":     "hp上限",
		"生命值上限":    "生命值上限",
	}
	for input, want := range cases {
		if got := tmpl.GetAlias(input); got != want {
			t.Fatalf("GetAlias(%q) = %q, want %q", input, got, want)
		}
	}
}
