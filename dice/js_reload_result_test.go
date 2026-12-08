package dice

import (
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func writeTestJsScript(t *testing.T, root, name, content string) {
	t.Helper()
	scriptsDir := filepath.Join(root, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("mkdir scripts dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
}

func TestJsLoadScriptsCountsMetadataFailure(t *testing.T) {
	root := switchToTempWorkdir(t)
	dataDir := filepath.Join(root, "dicedata")
	writeTestJsScript(t, dataDir, "bad.js", "// ==UserScript==\n// @name Bad\n// @depends invalid\n// ==/UserScript==\n")

	d := &Dice{
		Logger:     zap.NewNop().Sugar(),
		BaseConfig: BaseConfig{DataDir: dataDir},
	}
	if failures := d.JsLoadScripts(); failures != 1 {
		t.Fatalf("JsLoadScripts() = %d, want 1", failures)
	}
}

func TestJsLoadScriptsSucceedsWithoutFailures(t *testing.T) {
	root := switchToTempWorkdir(t)
	dataDir := filepath.Join(root, "dicedata")
	writeTestJsScript(t, dataDir, "good.js", "// ==UserScript==\n// @name Good\n// @version 1.0.0\n// @author tester\n// ==/UserScript==\n")

	d := &Dice{
		Logger:     zap.NewNop().Sugar(),
		BaseConfig: BaseConfig{DataDir: dataDir},
	}
	d.Config.DisabledJsScripts = map[string]bool{"Good": true}
	if failures := d.JsLoadScripts(); failures != 0 {
		t.Fatalf("JsLoadScripts() = %d, want 0", failures)
	}
}

func TestJsLoadScriptsIgnoresDisabledScriptDependencyFailure(t *testing.T) {
	root := switchToTempWorkdir(t)
	dataDir := filepath.Join(root, "dicedata")
	writeTestJsScript(t, dataDir, "disabled.js", "// ==UserScript==\n// @name Disabled\n// @version 1.0.0\n// @author tester\n// @depends missing:plugin:>=1.0.0\n// ==/UserScript==\n")

	d := &Dice{
		Logger:     zap.NewNop().Sugar(),
		BaseConfig: BaseConfig{DataDir: dataDir},
	}
	d.Config.DisabledJsScripts = map[string]bool{"Disabled": true}
	if failures := d.JsLoadScripts(); failures != 0 {
		t.Fatalf("JsLoadScripts() = %d, want 0（禁用脚本的依赖问题不应计入重载失败）", failures)
	}
}

func TestJsLoadScriptsCountsUnversionedMissingDependency(t *testing.T) {
	root := switchToTempWorkdir(t)
	dataDir := filepath.Join(root, "dicedata")
	writeTestJsScript(t, dataDir, "dep.js", "// ==UserScript==\n// @name NeedDep\n// @version 1.0.0\n// @author tester\n// @depends missing:plugin\n// ==/UserScript==\n")

	d := &Dice{
		Logger:     zap.NewNop().Sugar(),
		BaseConfig: BaseConfig{DataDir: dataDir},
	}
	// 第二次走元数据缓存，覆盖 buildJsScriptInfoFromCache 的约束解析。
	for i := 1; i <= 2; i++ {
		if failures := d.JsLoadScripts(); failures != 1 {
			t.Fatalf("第 %d 次 JsLoadScripts() = %d, want 1（无版本约束的缺失依赖应正常计数而不 panic）", i, failures)
		}
	}
}

func TestJsLoadScriptsHandlesUnversionedSatisfiedDependency(t *testing.T) {
	root := switchToTempWorkdir(t)
	dataDir := filepath.Join(root, "dicedata")
	writeTestJsScript(t, dataDir, "lib.js", "// ==UserScript==\n// @name Lib\n// @version 1.0.0\n// @author tester\n// ==/UserScript==\n")
	writeTestJsScript(t, dataDir, "user.js", "// ==UserScript==\n// @name User\n// @version 1.0.0\n// @author tester\n// @depends tester:Lib\n// ==/UserScript==\n")

	d := &Dice{
		Logger:     zap.NewNop().Sugar(),
		BaseConfig: BaseConfig{DataDir: dataDir},
	}
	d.Config.DisabledJsScripts = map[string]bool{"Lib": true, "User": true}
	// 依赖存在时 Constraint.Check 也会被调用；两次覆盖缓存命中路径。
	for i := 1; i <= 2; i++ {
		if failures := d.JsLoadScripts(); failures != 0 {
			t.Fatalf("第 %d 次 JsLoadScripts() = %d, want 0（无版本约束的已满足依赖不应失败）", i, failures)
		}
	}
}

func TestJsReloadResultStatus(t *testing.T) {
	cases := []struct {
		name   string
		result JsReloadResult
		want   string
	}{
		{name: "success", result: JsReloadResult{Total: 3, Failures: 0}, want: "success"},
		{name: "partial", result: JsReloadResult{Total: 3, Failures: 1}, want: "partial_failure"},
		{name: "failed", result: JsReloadResult{Total: 0, Failures: 2}, want: "failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.result.Status(); got != tc.want {
				t.Fatalf("Status() = %q, want %q", got, tc.want)
			}
		})
	}
}
