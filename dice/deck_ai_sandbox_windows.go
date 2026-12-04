//go:build windows

package dice

import "os/exec"

func setDeckAISandboxProcessGroup(cmd *exec.Cmd) {}

func killDeckAISandboxGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
