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
