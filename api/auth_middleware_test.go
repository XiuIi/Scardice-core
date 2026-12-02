package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"Scardice-core/dice"
)

func TestManagementAuthMiddlewareRouteMatrix(t *testing.T) {
	oldDice, oldDM := myDice, dm
	defer func() { myDice, dm = oldDice, oldDM }()

	manager := &dice.DiceManager{}
	manager.AccessTokens.Store("tok", true)
	myDice = &dice.Dice{Parent: manager}
	dm = manager

	e := echo.New()
	e.Use(managementAuthMiddleware)
	ok := func(c echo.Context) error { return c.String(http.StatusOK, "ok") }
	e.GET("/sd-api/preInfo", ok)
	e.GET("/sd-api/signin/salt", ok)
	e.POST("/sd-api/signin", ok)
	e.GET("/sd-api/utils/ga/:uid", ok)
	e.POST("/sd-api/force_stop", ok)
	e.GET("/sd-api/v2/openapi", ok)
	e.GET("/docs", ok)
	e.GET("/sd-api/baseInfo", ok)
	e.GET("/sd-api/utils/get_token", ok)
	e.GET("/", ok)

	cases := []struct {
		name   string
		method string
		path   string
		token  bool
		want   int
	}{
		{name: "preInfo public", method: http.MethodGet, path: "/sd-api/preInfo", want: http.StatusOK},
		{name: "signin salt public", method: http.MethodGet, path: "/sd-api/signin/salt", want: http.StatusOK},
		{name: "signin public", method: http.MethodPost, path: "/sd-api/signin", want: http.StatusOK},
		{name: "avatar public", method: http.MethodGet, path: "/sd-api/utils/ga/1", want: http.StatusOK},
		{name: "force stop self-check", method: http.MethodPost, path: "/sd-api/force_stop", want: http.StatusOK},
		{name: "huma v2 exempt", method: http.MethodGet, path: "/sd-api/v2/openapi", want: http.StatusOK},
		{name: "docs exempt", method: http.MethodGet, path: "/docs", want: http.StatusOK},
		{name: "static exempt", method: http.MethodGet, path: "/", want: http.StatusOK},
		{name: "baseInfo denied", method: http.MethodGet, path: "/sd-api/baseInfo", want: http.StatusForbidden},
		{name: "baseInfo token", method: http.MethodGet, path: "/sd-api/baseInfo", token: true, want: http.StatusOK},
		{name: "getToken denied", method: http.MethodGet, path: "/sd-api/utils/get_token", want: http.StatusForbidden},
		{name: "getToken token", method: http.MethodGet, path: "/sd-api/utils/get_token", token: true, want: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.token {
				req.Header.Set("token", "tok")
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}
