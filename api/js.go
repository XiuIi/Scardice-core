package api

import (
	"fmt"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"github.com/labstack/echo/v4"

	"Scardice-core/bootsound"
	"Scardice-core/dice"
	"Scardice-core/utils"
)

const jsExecTimeout = 30 * time.Second

func jsExec(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	if !myDice.Config.JsEnable {
		resp := c.JSON(200, map[string]interface{}{
			"result": false,
			"err":    "js扩展支持已关闭",
		})
		return resp
	}

	v := struct {
		Value string `json:"value"`
	}{}
	err := c.Bind(&v)
	if err != nil {
		return c.String(430, err.Error())
	}

	source := "(function(exports, require, module) {" + v.Value + "\n})()"
	if myDice.ExtLoopManager == nil || myDice.JsPrinter == nil {
		return c.JSON(200, map[string]interface{}{
			"result":  false,
			"err":     "JS 运行环境未初始化",
			"outputs": []string{},
		})
	}
	loop := myDice.ExtLoopManager.GetWebLoop()
	if loop == nil {
		return c.JSON(200, map[string]interface{}{
			"result":  false,
			"err":     "JS 运行环境未启动",
			"outputs": []string{},
		})
	}

	type execResult struct {
		ret     goja.Value
		err     error
		outputs []string
	}
	waitRun := make(chan execResult, 1)
	var execVM atomic.Pointer[goja.Runtime]

	accepted := loop.RunOnLoop(func(vm *goja.Runtime) {
		execVM.Store(vm)
		myDice.JsPrinter.BeginExecution()
		var ret goja.Value
		var runErr error
		defer func() {
			// 防止崩掉进程
			if r := recover(); r != nil {
				myDice.JsPrinter.Error(fmt.Sprintf("JS脚本报错: %v", r))
				runErr = fmt.Errorf("JS脚本报错: %v", r)
			}
			waitRun <- execResult{ret: ret, err: runErr, outputs: myDice.JsPrinter.EndExecution()}
		}()
		ret, runErr = vm.RunString(source)
	})
	if !accepted {
		return c.JSON(200, map[string]interface{}{
			"result":  false,
			"err":     "JS 运行环境未启动或正在重启",
			"outputs": []string{},
		})
	}

	var result execResult
	select {
	case result = <-waitRun:
	case <-time.After(jsExecTimeout):
		if vm := execVM.Load(); vm != nil {
			vm.Interrupt("JS 执行超时")
		}
		return c.JSON(200, map[string]interface{}{
			"result":  false,
			"err":     "JS 执行超时（30 秒），已中断",
			"outputs": []string{},
		})
	case <-c.Request().Context().Done():
		if vm := execVM.Load(); vm != nil {
			vm.Interrupt("请求已取消")
		}
		return nil
	}

	var retFinal interface{}
	if result.ret != nil {
		retFinal = result.ret.Export()
	}

	var errText interface{}
	if result.err != nil {
		errText = result.err.Error()
	}

	resp := c.JSON(200, map[string]interface{}{
		"result":  true,
		"ret":     retFinal,
		"outputs": result.outputs,
		"err":     errText,
	})

	return resp
}

func jsGetRecord(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if !myDice.Config.JsEnable || myDice.JsPrinter == nil {
		resp := c.JSON(200, map[string]interface{}{
			"outputs": []string{},
		})
		return resp
	}

	outputs := myDice.JsPrinter.DrainLive(true)
	resp := c.JSON(200, map[string]interface{}{
		"outputs": outputs,
	})
	return resp
}

func jsRecordStart(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if myDice.JsPrinter == nil {
		return c.JSON(http.StatusOK, map[string]interface{}{
			"result": false,
			"err":    "JS 运行环境未初始化",
		})
	}
	myDice.JsPrinter.StartLive()
	return c.JSON(http.StatusOK, map[string]interface{}{
		"result": true,
	})
}

func jsRecordStop(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if myDice.JsPrinter != nil {
		myDice.JsPrinter.StopLive()
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"result": true,
	})
}

func jsDelete(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	if !myDice.Config.JsEnable {
		resp := c.JSON(200, map[string]interface{}{
			"result": false,
			"err":    "js扩展支持已关闭",
		})
		return resp
	}

	v := struct {
		Filename string `json:"filename"`
	}{}
	err := c.Bind(&v)

	if err == nil && v.Filename != "" {
		for _, js := range myDice.JsScriptList {
			if js.Filename == v.Filename {
				dice.JsDelete(myDice, js)
				break
			}
		}
	}

	return c.JSON(http.StatusOK, nil)
}

func jsReload(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	// 尝试取锁，如果取不到，说明正在后台重载中
	// TODO:用户提示模式？
	locked := myDice.JsReloadLock.TryLock()
	if !locked {
		return c.JSON(http.StatusConflict, map[string]interface{}{
			"status":  "busy",
			"message": "JS 正在重载中，请稍候",
		})
	}
	defer myDice.JsReloadLock.Unlock()
	result := myDice.JsReload()
	if result.OK() && myDice.Config.JsEnable && myDice.Config.StartupSoundEnable {
		bootsound.PlayEventRepeat(bootsound.EventJSLoaded)
	}
	status := result.Status()
	message := "JS 重载完成"
	if status == "partial_failure" {
		message = fmt.Sprintf("JS 重载完成，但有 %d 个脚本加载失败", result.Failures)
	} else if status == "failed" {
		message = fmt.Sprintf("JS 重载失败，%d 个脚本加载失败", result.Failures)
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"status":   status,
		"total":    result.Total,
		"failures": result.Failures,
		"message":  message,
	})
}

func jsReloadStatus(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	progress := myDice.JsReloadProgressSnapshot()
	return c.JSON(http.StatusOK, progress)
}

func jsUpload(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}

	// -----------
	// Read file
	// -----------

	// Source
	file, err := c.FormFile("file")
	if err != nil {
		return err
	}
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer func(src multipart.File) {
		_ = src.Close()
	}(src)

	// Destination
	// fmt.Println("????", filepath.Join("./data/decks", file.Filename))
	file.Filename = strings.ReplaceAll(file.Filename, "/", "_")
	file.Filename = strings.ReplaceAll(file.Filename, "\\", "_")
	if err = utils.AtomicWriteReader(filepath.Join(myDice.BaseConfig.DataDir, "scripts", file.Filename), src, 0o644); err != nil {
		return err
	}

	return c.JSON(http.StatusOK, nil)
}

func jsList(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if !myDice.Config.JsEnable {
		resp := c.JSON(200, []*dice.JsScriptInfo{})
		return resp
	}

	type script struct {
		dice.JsScriptInfo
		BuiltinUpdated bool `json:"builtinUpdated"`
	}
	scripts := make([]*script, 0, len(myDice.JsScriptList))
	for _, info := range myDice.JsScriptList {
		temp := script{
			JsScriptInfo:   *info,
			BuiltinUpdated: info.Builtin && !myDice.JsBuiltinDigestSet[info.Digest],
		}
		scripts = append(scripts, &temp)
	}

	return c.JSON(http.StatusOK, scripts)
}

func jsShutdown(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(http.StatusOK, map[string]interface{}{
			"testMode": true,
		})
	}

	if !myDice.JsReloadLock.TryLock() {
		return c.JSON(http.StatusConflict, map[string]interface{}{
			"status":  "busy",
			"message": "JS 正在重载中，请稍候",
		})
	}
	defer myDice.JsReloadLock.Unlock()
	if myDice.Config.JsEnable {
		myDice.JsShutdown()
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"result": true,
	})
}

func jsStatus(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]interface{}{
		"result": true,
		"status": myDice.Config.JsEnable,
	})
}

func jsEnable(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	v := struct {
		Name string `form:"name" json:"name"`
	}{}
	err := c.Bind(&v)

	if err == nil {
		dice.JsEnable(myDice, v.Name)
		return c.JSON(http.StatusOK, map[string]interface{}{
			"result": true,
			"name":   v.Name,
		})
	}
	return c.JSON(http.StatusBadRequest, nil)
}

func jsDisable(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return c.JSON(200, map[string]interface{}{
			"testMode": true,
		})
	}
	v := struct {
		Name string `form:"name" json:"name"`
	}{}
	err := c.Bind(&v)

	if err == nil {
		dice.JsDisable(myDice, v.Name)
		return c.JSON(http.StatusOK, map[string]interface{}{
			"result": true,
			"name":   v.Name,
		})
	}

	return c.JSON(http.StatusBadRequest, nil)
}

func jsCheckUpdate(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return Error(&c, "展示模式不支持该操作", Response{"testMode": true})
	}
	v := struct {
		Filename string `json:"filename"`
	}{}
	err := c.Bind(&v)

	if err == nil && v.Filename != "" {
		for _, jsScript := range myDice.JsScriptList {
			if jsScript.Filename == v.Filename {
				oldJs, newJs, tempFileName, errUpdate := myDice.JsCheckUpdate(jsScript)
				if errUpdate != nil {
					return Error(&c, errUpdate.Error(), Response{})
				}
				return Success(&c, Response{
					"old":          oldJs,
					"new":          newJs,
					"format":       "javascript",
					"filename":     jsScript.Filename,
					"tempFileName": tempFileName,
				})
			}
		}
		return Error(&c, "未找到脚本", Response{})
	}
	return Success(&c, Response{})
}

func jsUpdate(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	if dm.JustForTest {
		return Error(&c, "展示模式不支持该操作", Response{"testMode": true})
	}
	if !myDice.Config.JsEnable {
		return Error(&c, "js扩展支持已关闭", Response{})
	}

	v := struct {
		Filename     string `json:"filename"`
		TempFileName string `json:"tempFileName"`
	}{}
	err := c.Bind(&v)

	if err == nil && v.Filename != "" {
		for _, jsScript := range myDice.JsScriptList {
			if jsScript.Filename == v.Filename {
				err = myDice.JsUpdate(jsScript, v.TempFileName)
				if err != nil {
					return Error(&c, err.Error(), Response{})
				}
				myDice.MarkModified()
				break
			}
		}
	}
	return Success(&c, Response{})
}
