//go:build linux

package bootsound

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// playAudioFile 使用 mpv 播放 WAV，阻塞到播放结束。
// 只允许 mpv，避免回退到会因 argv[0] 误判进入 raw 模式、把 WAV 当无头 PCM 播放的播放器。
func playAudioFile(path string, _ time.Duration) (string, error) {
	mpvPath, err := exec.LookPath("mpv")
	if err != nil {
		return "", errors.New("未检测到 mpv")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mpvPath,
		"--no-config",
		"--no-video",
		"--audio-display=no",
		"--really-quiet",
		"--audio-samplerate=48000",
		"--audio-channels=mono",
		"--audio-format=s16",
		path,
	)
	if runErr := cmd.Run(); runErr != nil {
		return "mpv", fmt.Errorf("mpv 播放失败：%w", runErr)
	}
	return "mpv", nil
}
