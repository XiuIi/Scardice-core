package api

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/robfig/cron/v3"

	"Scardice-core/dice"
	"Scardice-core/utils/crypto"
)

type backupFileItem struct {
	Name      string `json:"name"`
	FileSize  int64  `json:"fileSize"`
	Selection int64  `json:"selection"`
}

func ReverseSlice(s interface{}) {
	size := reflect.ValueOf(s).Len()
	swap := reflect.Swapper(s)
	for i, j := 0, size-1; i < j; i, j = i+1, j-1 {
		swap(i, j)
	}
}

func backupGetList(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}

	reFn := regexp.MustCompile(`^(bak_\d{6}_\d{6}(?:_auto)?_r([0-9a-f]+))_([0-9a-f]{8})\.zip$`)

	items := make([]*backupFileItem, 0)
	_ = filepath.Walk(dice.BackupDir, func(path string, info fs.FileInfo, err error) error {
		// 单个文件/子目录不可读时跳过，不能让整个列表遍历中止。
		if err != nil || info == nil {
			return nil
		}
		if !info.IsDir() {
			fn := info.Name()
			// 打包中的临时文件大小还在变化，不展示给前端
			if strings.HasSuffix(fn, dice.BackupTempSuffix) {
				return nil
			}
			matches := reFn.FindStringSubmatch(fn)
			selection := int64(0)
			if len(matches) == 4 {
				hashed := crypto.CalculateSHA512Str([]byte(matches[1]))
				if hashed[:8] == matches[3] {
					selection, _ = strconv.ParseInt(matches[2], 16, 64)
				} else {
					selection = -1
				}
			}

			items = append(items, &backupFileItem{
				Name:      fn,
				FileSize:  info.Size(),
				Selection: selection,
			})
		}
		return nil
	})

	ReverseSlice(items)
	return c.JSON(http.StatusOK, map[string]interface{}{
		"items": items,
	})
}

func backupDownload(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}

	name := c.QueryParam("name")
	if name != "" && (!strings.Contains(name, "/")) && (!strings.Contains(name, "\\")) {
		return c.Attachment(dice.BackupDir+"/"+name, name)
	}
	return c.JSON(http.StatusOK, nil)
}

func backupDelete(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}

	var err error
	name := c.QueryParam("name")
	if name != "" && (!strings.Contains(name, "/")) && (!strings.Contains(name, "\\")) {
		err = os.Remove(dice.BackupDir + "/" + name)
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"success": err == nil,
	})
}

func backupBatchDelete(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return Error(&c, "展示模式不支持该操作", Response{"testMode": true})
	}

	v := struct {
		Names []string `json:"names"`
	}{}
	err := c.Bind(&v)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}

	fails := make([]string, 0, len(v.Names))
	for _, name := range v.Names {
		if name != "" && (!strings.Contains(name, "/")) && (!strings.Contains(name, "\\")) {
			err = os.Remove(dice.BackupDir + "/" + name)
			if err != nil {
				fails = append(fails, name)
			}
		}
	}

	if len(fails) == 0 {
		return Success(&c, Response{})
	}
	return Error(&c, "失败列表", Response{
		"fails": fails,
	})
}

// 快速备份
func backupExec(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}

	v := struct {
		Selection uint64 `json:"selection"`
	}{}
	err := c.Bind(&v)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}

	_, err = dm.Backup(dice.BackupSelection(v.Selection), false)
	resp := map[string]interface{}{
		"success": err == nil,
	}
	if err != nil {
		resp["err"] = err.Error()
	}
	return c.JSON(http.StatusOK, resp)
}

// 备份进度
func backupProgressStatus(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	return c.JSON(http.StatusOK, dm.BackupProgressSnapshot())
}

type backupConfig struct {
	AutoBackupEnable    bool   `json:"autoBackupEnable"`
	AutoBackupTime      string `json:"autoBackupTime"`
	AutoBackupSelection uint64 `json:"autoBackupSelection"`

	BackupCleanStrategy  int    `json:"backupCleanStrategy"`
	BackupCleanKeepCount int    `json:"backupCleanKeepCount"`
	BackupCleanKeepDur   string `json:"backupCleanKeepDur"`
	BackupCleanTrigger   int    `json:"backupCleanTrigger"`
	BackupCleanCron      string `json:"backupCleanCron"`
}

func backupConfigGet(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	bc := backupConfig{}
	bc.AutoBackupEnable = dm.AutoBackupEnable
	bc.AutoBackupTime = dm.AutoBackupTime
	bc.AutoBackupSelection = uint64(dm.AutoBackupSelection)
	bc.BackupCleanStrategy = int(dm.BackupCleanStrategy)
	bc.BackupCleanKeepCount = dm.BackupCleanKeepCount
	bc.BackupCleanKeepDur = dm.BackupCleanKeepDur.String()
	bc.BackupCleanTrigger = int(dm.BackupCleanTrigger)
	bc.BackupCleanCron = dm.BackupCleanCron
	return c.JSON(http.StatusOK, bc)
}

func backupConfigSave(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}

	v := backupConfig{}
	err := c.Bind(&v)
	if err != nil {
		return c.String(430, "")
	}

	// 先完整校验，再写 dm，避免保存到一半留下非法清理配置。
	autoBackupTime := strings.TrimSpace(v.AutoBackupTime)
	if v.AutoBackupEnable {
		if autoBackupTime == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "自动备份间隔不能为空"})
		}
		if _, err := cron.ParseStandard(autoBackupTime); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "自动备份间隔不是合法的 cron 表达式"})
		}
	}

	cleanStrategy := dice.BackupCleanStrategy(v.BackupCleanStrategy)
	cleanKeepCount := dm.BackupCleanKeepCount
	cleanKeepDur := dm.BackupCleanKeepDur
	cleanTrigger := dice.BackupCleanTrigger(v.BackupCleanTrigger)
	cleanCron := strings.TrimSpace(v.BackupCleanCron)

	if cleanStrategy < dice.BackupCleanStrategyDisabled || cleanStrategy > dice.BackupCleanStrategyByTime {
		cleanStrategy = dice.BackupCleanStrategyDisabled
	}
	switch cleanStrategy {
	case dice.BackupCleanStrategyByCount:
		if v.BackupCleanKeepCount <= 0 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "保留数量必须大于 0"})
		}
		cleanKeepCount = v.BackupCleanKeepCount
	case dice.BackupCleanStrategyByTime:
		dur, err := time.ParseDuration(strings.TrimSpace(v.BackupCleanKeepDur))
		if err != nil || dur <= 0 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "保留时间必须大于 0，例如 168h"})
		}
		cleanKeepDur = dur
	}
	if cleanTrigger&dice.BackupCleanTriggerCron > 0 {
		if cleanCron == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "定时清理的 cron 表达式不能为空"})
		}
		if _, err := cron.ParseStandard(cleanCron); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "定时清理的 cron 表达式不合法"})
		}
	}

	dm.AutoBackupEnable = v.AutoBackupEnable
	dm.AutoBackupTime = autoBackupTime
	dm.AutoBackupSelection = dice.BackupSelection(v.AutoBackupSelection)
	dm.BackupCleanStrategy = cleanStrategy
	dm.BackupCleanKeepCount = cleanKeepCount
	dm.BackupCleanKeepDur = cleanKeepDur
	dm.BackupCleanTrigger = cleanTrigger
	dm.BackupCleanCron = cleanCron

	dm.ResetAutoBackup()
	dm.ResetBackupClean()
	dm.Save()
	return c.String(http.StatusOK, "")
}
