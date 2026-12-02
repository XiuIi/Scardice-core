package dice

import (
	"io"
	"net/http"
	"time"
)

func GetCloudContent(urls []string, etag string) (int, []byte, error) {
	// 牌堆抽取可能持有读锁；云端请求必须有上限，避免长时间卡住 reload。
	client := &http.Client{Timeout: 15 * time.Second}
	for _, url := range urls {
		req, err := http.NewRequest(http.MethodGet, url, http.NoBody)
		if err != nil {
			return 0, nil, err
		}
		// req.Header.Add("Accept", "application/toml;application/json")
		if etag != "" {
			req.Header.Add("If-None-Match", etag)
		}
		resp, err := client.Do(req) //nolint:gosec
		if err != nil {
			continue
		}

		switch resp.StatusCode {
		case http.StatusNotModified:
			_ = resp.Body.Close()
			return http.StatusNotModified, nil, nil
		case http.StatusOK:
			newData, err := io.ReadAll(resp.Body)
			if err != nil {
				return 0, nil, err
			}
			return http.StatusOK, newData, nil
		default:
			return resp.StatusCode, nil, nil
		}
	}
	return http.StatusInternalServerError, nil, nil
}
