package api

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
)

const (
	outputStyleSuffixMaxRunes      = 50
	outputStyleExtraHiddenLimit    = 50
	outputStyleExtraHiddenMinRunes = 3
	outputStyleExtraHiddenMaxRunes = 200
	outputStylePreviewMaxRunes     = 20000
)

func outputStyleGet(c echo.Context) error {
	if !doAuth(c) {
		return c.NoContent(http.StatusForbidden)
	}
	return Success(&c, Response{
		"config": myDice.GetOutputStyleConfig(),
		"audit":  myDice.GetOutputStyleAudit(),
	})
}

func outputStyleSet(c echo.Context) error {
	if !doAuth(c) {
		return c.NoContent(http.StatusForbidden)
	}
	if dm.JustForTest {
		return Error(&c, "展示模式不支持该操作", Response{"testMode": true})
	}

	var cfg dice.OutputStyleConfig
	if err := c.Bind(&cfg); err != nil {
		return Error(&c, "配置格式不正确："+err.Error(), Response{})
	}
	cfg.ReplySuffix = strings.TrimSpace(cfg.ReplySuffix)
	if utf8.RuneCountInString(cfg.ReplySuffix) > outputStyleSuffixMaxRunes {
		return Error(&c, "统一后缀不能超过 50 个字符", Response{})
	}

	hidden := make([]string, 0, len(cfg.ExtraHidden))
	seen := make(map[string]struct{}, len(cfg.ExtraHidden))
	for _, item := range cfg.ExtraHidden {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		count := utf8.RuneCountInString(item)
		if count < outputStyleExtraHiddenMinRunes {
			return Error(&c, "额外隐藏内容每项至少需要 3 个字符", Response{})
		}
		if count > outputStyleExtraHiddenMaxRunes {
			return Error(&c, "额外隐藏内容每项不能超过 200 个字符", Response{})
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		hidden = append(hidden, item)
	}
	if len(hidden) > outputStyleExtraHiddenLimit {
		return Error(&c, "额外隐藏内容不能超过 50 项", Response{})
	}
	cfg.ExtraHidden = hidden

	myDice.SetOutputStyleConfig(cfg)
	myDice.MarkModified()
	myDice.Save(false)
	return Success(&c, Response{})
}

func outputStyleTest(c echo.Context) error {
	if !doAuth(c) {
		return c.NoContent(http.StatusForbidden)
	}
	var req struct {
		Text   string                  `json:"text"`
		Config *dice.OutputStyleConfig `json:"config"`
	}
	if err := c.Bind(&req); err != nil {
		return Error(&c, "预览内容格式不正确："+err.Error(), Response{})
	}
	if utf8.RuneCountInString(req.Text) > outputStylePreviewMaxRunes {
		return Error(&c, "预览内容不能超过 20000 个字符", Response{})
	}
	var text string
	var hits []string
	if req.Config != nil {
		text, hits = dice.PreviewOutputStyleWithConfig(*req.Config, req.Text)
	} else {
		text, hits = myDice.PreviewOutputStyle(req.Text)
	}
	return Success(&c, Response{
		"text": text,
		"hits": hits,
	})
}

func outputStyleAuditClear(c echo.Context) error {
	if !doAuth(c) {
		return c.NoContent(http.StatusForbidden)
	}
	if dm.JustForTest {
		return Error(&c, "展示模式不支持该操作", Response{"testMode": true})
	}
	myDice.ClearOutputStyleAudit()
	return Success(&c, Response{})
}

func outputStyleAuditGet(c echo.Context) error {
	if !doAuth(c) {
		return c.NoContent(http.StatusForbidden)
	}
	return Success(&c, Response{
		"audit": myDice.GetOutputStyleAudit(),
	})
}
