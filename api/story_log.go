package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
	"Scardice-core/dice/service"
	"Scardice-core/dice/storylog"
	"Scardice-core/model"
)

const maxLogPageSize = 500

func clampLogPageSize(size int) int {
	if size > maxLogPageSize {
		return maxLogPageSize
	}
	return size
}

func storyGetInfo(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	info, err := service.LogGetInfo(myDice.DBOperator)
	if err != nil {
		myDice.Logger.Error("storyGetInfo", err)
		return c.JSON(http.StatusInternalServerError, err)
	}
	return c.JSON(http.StatusOK, info)
}

// Deprecated: replaced by page
func storyGetLogs(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	logs, err := service.LogGetLogs(myDice.DBOperator)
	if err != nil {
		myDice.Logger.Error("storyGetLogs", err)
		return c.JSON(http.StatusInternalServerError, err)
	}
	return c.JSON(http.StatusOK, logs)
}

func storyGetLogPage(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	v := service.QueryLogPage{}
	err := c.Bind(&v)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}

	if v.PageNum < 1 {
		v.PageNum = 1
	}
	if v.PageSize <= 0 {
		v.PageSize = 20
	} else {
		v.PageSize = clampLogPageSize(v.PageSize)
	}

	total, page, err := service.LogGetLogPage(myDice.DBOperator, &v)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}

	return Success(&c, Response{
		"data":     page,
		"total":    total,
		"pageNum":  v.PageNum,
		"pageSize": len(page),
	})
}

// Deprecated: replaced by page
func storyGetItems(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	lines, err := service.LogGetAllLines(myDice.DBOperator, c.QueryParam("groupId"), c.QueryParam("name"))
	if err != nil {
		myDice.Logger.Error("storyGetItems", err)
		return c.JSON(http.StatusInternalServerError, err)
	}
	return c.JSON(http.StatusOK, lines)
}

func storyGetItemPage(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}

	v := service.QueryLogLinePage{}
	err := c.Bind(&v)
	if err != nil {
		myDice.Logger.Error("storyGetItemPage", err)
		return c.JSON(http.StatusInternalServerError, err)
	}
	if v.PageNum < 1 {
		v.PageNum = 1
	}
	if v.PageSize <= 0 {
		v.PageSize = 10
	} else {
		v.PageSize = clampLogPageSize(v.PageSize)
	}

	lines, err := service.LogGetLinePage(myDice.DBOperator, &v)
	if err != nil {
		myDice.Logger.Error("storyGetItemPage", err)
		return c.JSON(http.StatusInternalServerError, err)
	}
	return c.JSON(http.StatusOK, lines)
}

func storyDelLog(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	// 前端 DELETE 用 query 传参；保留 JSON body 作为 API 兼容入口。
	groupID := strings.TrimSpace(c.QueryParam("groupId"))
	name := strings.TrimSpace(c.QueryParam("name"))
	if groupID == "" || name == "" {
		var v model.LogInfo
		if err := c.Bind(&v); err == nil {
			if groupID == "" {
				groupID = strings.TrimSpace(v.GroupID)
			}
			if name == "" {
				name = strings.TrimSpace(v.Name)
			}
		}
	}
	if groupID == "" || name == "" {
		return c.JSON(http.StatusBadRequest, false)
	}
	// 正在记录的当前日志不能直接删：群的 LogCurID/LogCurName/LogOn 仍指向它，
	// 重启或下一条消息会按名字重建，表面删除、实际又回来。先让用户 .log off。
	deleteLog := func() error { return service.LogDelete(myDice.DBOperator, groupID, name) }
	var err error
	deletedInGroup := false
	if myDice.ImSession != nil && myDice.ImSession.ServiceAtNew != nil {
		if group, ok := myDice.ImSession.ServiceAtNew.Load(groupID); ok && group != nil {
			deletedInGroup = true
			err = group.DeleteLogIfInactive(name, deleteLog)
			if errors.Is(err, dice.ErrLogIsRecording) {
				return Error(&c, "该日志正在记录中，请先在群里发送 .log off 关闭记录后再删除", Response{})
			}
		}
	}
	if !deletedInGroup {
		err = deleteLog()
	}
	if err != nil {
		if errors.Is(err, service.ErrLogNotFound) {
			return c.JSON(http.StatusNotFound, false)
		}
		myDice.Logger.Error("storyDelLog", "failed to delete", err)
		return c.JSON(http.StatusInternalServerError, false)
	}
	return c.JSON(http.StatusOK, true)
}

func storyDownloadLog(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	groupID := strings.TrimSpace(c.QueryParam("groupId"))
	name := strings.TrimSpace(c.QueryParam("name"))
	if groupID == "" || name == "" {
		return Error(&c, "groupId 和 name 不能为空", Response{})
	}
	if group, ok := myDice.ImSession.ServiceAtNew.Load(groupID); ok && dice.LogGapIncompleteForUpload(group) {
		return Error(&c, dice.LogGapUploadBlockText("下载日志"), Response{})
	}

	path, filename, err := storylog.ExportLocalZip(storylog.UploadEnv{
		Db:      myDice.DBOperator,
		Log:     myDice.Logger,
		GroupID: groupID,
		LogName: name,
	})
	if err != nil {
		myDice.Logger.Warn("storyDownloadLog", err)
		return Error(&c, "导出日志失败："+err.Error(), Response{})
	}
	defer func() { _ = os.RemoveAll(filepath.Dir(path)) }()
	return c.Attachment(path, filename)
}

func storyUploadLog(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	v := &model.LogInfo{}
	_ = c.Bind(&v)
	if group, ok := myDice.ImSession.ServiceAtNew.Load(v.GroupID); ok && dice.LogGapIncompleteForUpload(group) {
		return Error(&c, dice.LogGapUploadBlockText("上传日志"), Response{})
	}
	url, notice, err := logSendToBackend(v.GroupID, v.Name)
	if err != nil {
		myDice.Logger.Error("storyUploadLog", err)
		return c.JSON(http.StatusInternalServerError, err.Error())
	}
	ret := fmt.Sprintf("跑团日志已上传服务器，链接如下：<br/>%s", url)
	if notice != "" {
		ret += "<br/>" + notice
	}
	return c.JSON(http.StatusOK, ret)
}

func storyGetLogBackupList(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	list, err := dice.StoryLogBackupList(myDice)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}
	return Success(&c, Response{
		"data": list,
	})
}

func storyDownloadLogBackup(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	name := c.QueryParam("name")
	path, err := dice.StoryLogBackupDownloadPath(myDice, name)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}
	return c.Attachment(path, name)
}

func storyBatchDeleteLogBackup(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}

	v := struct {
		Names []string `json:"names"`
	}{}
	err := c.Bind(&v)
	if err != nil {
		return Error(&c, err.Error(), Response{})
	}
	fails := dice.StoryLogBackupBatchDelete(myDice, v.Names)
	if len(fails) > 0 {
		return Error(&c, fmt.Sprintf("部分备份删除失败：%s", strings.Join(fails, "，")), Response{})
	}
	return Success(&c, Response{})
}

func logSendToBackend(groupID string, logName string) (string, string, error) {
	ctx := &dice.MsgContext{
		Dice:     myDice,
		EndPoint: myDice.UIEndpoint,
	}

	return dice.LogSendToBackend(ctx, groupID, logName)
}
