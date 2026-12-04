package api

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
)

const deckAIImportRequestMaxBytes = 32<<20 + 2<<20

func deckAIWritableMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if dm != nil && dm.JustForTest {
			return deckAIError(c, "展示模式下不能修改 AI 转换")
		}
		return next(c)
	}
}

func deckAIManager() *dice.DeckAIManager {
	if myDice == nil || myDice.Parent == nil {
		return nil
	}
	return myDice.Parent.DeckAI
}

func deckAIError(c echo.Context, msg string) error {
	return c.JSON(http.StatusOK, map[string]any{
		"result": false,
		"err":    msg,
	})
}

func deckAIRespondConfig(c echo.Context, view *dice.DeckAIConfigView) error {
	return c.JSON(http.StatusOK, map[string]any{
		"result": true,
		"config": view,
	})
}

func deckAIConfigGet(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	return c.JSON(http.StatusOK, m.ConfigView())
}

func deckAIConfigSet(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.Bind(&req); err != nil {
		return deckAIError(c, "请求格式不正确")
	}
	view, err := m.SetEnabled(req.Enabled)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIProviderUpsert(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	var req dice.DeckAIProviderInput
	if err := c.Bind(&req); err != nil {
		return deckAIError(c, "请求格式不正确")
	}
	view, err := m.UpsertProvider(req)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIProviderClearKey(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	view, err := m.ClearProviderKey(c.Param("pid"))
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIProviderTest(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	result, err := m.TestProvider(c.Param("pid"))
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{
		"result": true,
		"config": m.ConfigView(),
		"models": result,
	})
}

func deckAIProviderModels(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	refresh := c.QueryParam("refresh") == "1"
	if refresh && dm != nil && dm.JustForTest {
		return deckAIError(c, "展示模式下不能刷新模型列表")
	}
	result, err := m.FetchModels(c.Param("pid"), refresh)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, result)
}

func deckAIProviderDelete(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	view, err := m.DeleteProvider(c.Param("pid"))
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIPresetUpsert(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	var req dice.DeckAIPresetInput
	if err := c.Bind(&req); err != nil {
		return deckAIError(c, "请求格式不正确")
	}
	view, err := m.UpsertPreset(req)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIPresetActivate(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	view, err := m.ActivatePreset(c.Param("mid"))
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIPresetDelete(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	view, err := m.DeletePreset(c.Param("mid"))
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return deckAIRespondConfig(c, view)
}

func deckAIPrompt(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"version": dice.DeckAIPromptVersion,
		"text":    dice.DeckAIPromptText(),
	})
}

func deckAIImport(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	limits := m.Snapshot().Limits
	maxUploadMB := limits.MaxUploadMB
	if maxUploadMB <= 0 {
		maxUploadMB = 32
	}
	requestMaxBytes := maxUploadMB<<20 + 2<<20
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, requestMaxBytes)
	file, header, err := c.Request().FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return deckAIError(c, fmt.Sprintf("文件超过 %dMB", maxUploadMB))
		}
		return deckAIError(c, "请选择要上传的文件")
	}
	defer func() { _ = file.Close() }()
	job, err := m.Import(file, header.Filename, header.Size)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{
		"result": true,
		"job":    job.MetaSnapshot(),
	})
}

func deckAIJobByID(c echo.Context) (*dice.DeckAIJob, error) {
	m := deckAIManager()
	if m == nil {
		return nil, errors.New("AI 转换未初始化")
	}
	job := m.Job(c.Param("id"))
	if job == nil {
		return nil, errors.New("任务不存在")
	}
	return job, nil
}

func deckAIJobs(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	return c.JSON(http.StatusOK, map[string]any{
		"result": true,
		"jobs":   m.ListJobs(),
	})
}

func deckAIJobGet(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{
		"result": true,
		"job":    job.MetaSnapshot(),
	})
}

func deckAIJobCandidate(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	var req struct {
		Index int `json:"index"`
	}
	if err := c.Bind(&req); err != nil {
		return deckAIError(c, "请求格式不正确")
	}
	meta, err := m.SelectCandidate(job.ID, req.Index)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{"result": true, "job": meta})
}

func deckAIJobConvert(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	meta, err := m.Convert(job.ID)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{"result": true, "job": meta})
}

func deckAIJobCancel(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	meta, err := m.Cancel(job.ID)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{"result": true, "job": meta})
}

func deckAIJobRetry(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	meta, err := m.Retry(job.ID)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{"result": true, "job": meta})
}

func deckAIJobDelete(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	m := deckAIManager()
	if m == nil {
		return deckAIError(c, "AI 转换未初始化")
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIError(c, err.Error())
	}
	if err := m.DeleteJob(job.ID); err != nil {
		return deckAIError(c, err.Error())
	}
	return c.JSON(http.StatusOK, map[string]any{"result": true})
}

func deckAIDownloadError(c echo.Context, msg string) error {
	return c.JSON(http.StatusBadRequest, map[string]any{"err": msg})
}

func deckAIJobFile(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIDownloadError(c, err.Error())
	}
	kind := c.QueryParam("kind")
	var name string
	switch kind {
	case "source":
		name = "source.raw"
	case "candidate":
		name = "source.txt"
	case "parser":
		name = "parser.js"
	case "result":
		name = "result.payload"
	case "log":
		name = "job.log"
	default:
		return deckAIDownloadError(c, "不支持的文件类型")
	}
	data, err := os.ReadFile(filepath.Join(job.Dir, name))
	if err != nil {
		return c.NoContent(http.StatusNotFound)
	}
	filename := kind + filepath.Ext(name)
	if kind == "result" {
		filename = dice.DeckAIResultFileName(job.MetaSnapshot())
	}
	disposition := "inline"
	if c.QueryParam("download") == "1" {
		disposition = "attachment"
	}
	headers := c.Response().Header()
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Content-Security-Policy", filePreviewContentSecurityPolicy)
	headers.Set("Content-Disposition", deckAIContentDisposition(disposition, filename))
	return c.Blob(http.StatusOK, "text/plain; charset=utf-8", data)
}

func deckAIJobBundle(c echo.Context) error {
	if !doAuth(c) {
		return c.JSON(http.StatusForbidden, nil)
	}
	job, err := deckAIJobByID(c)
	if err != nil {
		return deckAIDownloadError(c, err.Error())
	}
	meta := job.MetaSnapshot()
	if meta == nil {
		return deckAIDownloadError(c, "任务信息不存在")
	}
	headers := c.Response().Header()
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Content-Security-Policy", filePreviewContentSecurityPolicy)

	if !meta.IsZip && (meta.Status == dice.DeckAIJobStatusReady || meta.Status == dice.DeckAIJobStatusDone) {
		data, err := os.ReadFile(filepath.Join(job.Dir, "result.payload"))
		if err != nil {
			return c.NoContent(http.StatusNotFound)
		}
		contentType := mime.TypeByExtension(meta.ResultExt)
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		headers.Set("Content-Disposition", deckAIContentDisposition("attachment", dice.DeckAIResultFileName(meta)))
		return c.Blob(http.StatusOK, contentType, data)
	}

	data, filename, err := dice.BuildDeckAIBundle(job)
	if err != nil {
		return deckAIDownloadError(c, err.Error())
	}
	headers.Set("Content-Disposition", deckAIContentDisposition("attachment", filename))
	return c.Blob(http.StatusOK, "application/zip", data)
}

func deckAIContentDisposition(disposition, filename string) string {
	ext := filepath.Ext(filename)
	fallback := "deck" + ext
	if fallback == "deck" {
		fallback = "deck.bin"
	}
	return fmt.Sprintf("%s; filename=%q; filename*=UTF-8''%s", disposition, fallback, url.PathEscape(filename))
}
