package dice

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	deckAIBundleMaxBytes       = 64 << 20
	deckAIExportResultMaxBytes = 32 << 20
)

// DeckAIResultFileName 生成单文件下载名：<base>-ai-<时间>-<shortid><ext>。
func DeckAIResultFileName(meta *DeckAIJobMeta) string {
	if meta == nil {
		return "deck.json"
	}
	ext := meta.ResultExt
	if ext == "" {
		ext = ".json"
	}
	base := strings.TrimSuffix(meta.ResultName, path.Ext(meta.ResultName))
	if base == "" {
		base = "deck"
	}
	base = sanitizeDeckAISourceName(base)
	short := meta.ID
	if len(short) > 8 {
		short = short[:8]
	}
	return fmt.Sprintf("%s-ai-%s-%s%s", base, time.Now().Format("20060102-150405"), short, ext)
}

// BuildDeckAIBundle 打包 .deck：结果文件 + 资源，保持相对路径。
// 不写 data/decks，也不引用 data/decks 里的任何文件。
func BuildDeckAIBundle(job *DeckAIJob) ([]byte, string, error) {
	if job == nil || job.Meta == nil {
		return nil, "", errors.New("任务不存在")
	}
	meta := job.MetaSnapshot()
	if meta.Status != DeckAIJobStatusDone && meta.Status != DeckAIJobStatusReady {
		return nil, "", errors.New("任务还没有可下载的结果")
	}
	result, err := os.ReadFile(filepath.Join(job.Dir, "result.payload"))
	if err != nil {
		return nil, "", errors.New("读取结果文件失败")
	}
	if len(result) > deckAIExportResultMaxBytes {
		return nil, "", fmt.Errorf("结果超过 %dMB", deckAIExportResultMaxBytes>>20)
	}

	candidate := deckAICandidateAt(meta, meta.CandidateIndex)
	candidateRel := ""
	if candidate != nil {
		candidateRel = strings.TrimPrefix(candidate.Path, "bundle/")
	}

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	total := int64(0)
	writeEntry := func(name string, data []byte) error {
		if name == "" || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") {
			return errors.New("打包路径不正确")
		}
		total += int64(len(data))
		if total > deckAIBundleMaxBytes {
			return errors.New("资源超过 32MB，可仅下载牌堆文件")
		}
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o644)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return errors.New("写入压缩包失败")
		}
		_, err = entry.Write(data)
		return err
	}

	resultRel := meta.ResultName
	if resultRel == "" {
		resultRel = "deck.json"
	}
	if meta.IsZip && candidateRel != "" {
		dir := path.Dir(candidateRel)
		if dir == "." {
			dir = ""
		}
		resultRel = path.Join(dir, resultRel)
		bundleRoot := filepath.Join(job.Dir, "bundle")
		err := filepath.WalkDir(bundleRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(bundleRoot, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if shouldSkipDeckAIArchiveEntry(rel) {
					return fs.SkipDir
				}
				return nil
			}
			if shouldSkipDeckAIArchiveEntry(rel) {
				return nil
			}
			if rel == candidateRel || rel == resultRel {
				return nil
			}
			// 排除其他牌堆文件和 .deck；info.yaml 作为资源保留。
			if isDeckAIDeckFileName(rel) && !strings.EqualFold(path.Base(rel), "info.yaml") {
				return nil
			}
			if path.Ext(rel) == "" {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(rel), ".deck") {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			return writeEntry(rel, data)
		})
		if err != nil {
			_ = writer.Close()
			return nil, "", err
		}
	}
	if err := writeEntry(resultRel, result); err != nil {
		_ = writer.Close()
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", errors.New("生成压缩包失败")
	}
	if buffer.Len() > deckAIExportResultMaxBytes {
		return nil, "", fmt.Errorf("压缩包超过 %dMB", deckAIExportResultMaxBytes>>20)
	}

	data := buffer.Bytes()
	if err := validateDeckAIBundle(data, resultRel); err != nil {
		return nil, "", err
	}
	base := strings.TrimSuffix(meta.ResultName, path.Ext(meta.ResultName))
	if base == "" || base == "." {
		base = "deck"
	}
	base = sanitizeDeckAISourceName(base)
	short := meta.ID
	if len(short) > 8 {
		short = short[:8]
	}
	filename := fmt.Sprintf("%s-ai-%s-%s.deck", base, time.Now().Format("20060102-150405"), short)
	return data, filename, nil
}

func isDeckAIDeckFileName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".json", ".jsonc", ".hjson", ".yaml", ".yml", ".toml", ".deck":
		return true
	}
	return false
}

func validateDeckAIBundle(data []byte, resultRel string) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return errors.New("打包结果无法读取")
	}
	deckFiles := 0
	var resultData []byte
	for _, file := range reader.File {
		if strings.EqualFold(path.Base(file.Name), "info.yaml") {
			continue
		}
		if !isDeckAIDeckFileName(file.Name) || strings.HasSuffix(strings.ToLower(file.Name), ".deck") {
			continue
		}
		deckFiles++
		if file.Name == resultRel {
			rc, err := file.Open()
			if err != nil {
				return errors.New("读取打包结果失败")
			}
			resultData, err = io.ReadAll(io.LimitReader(rc, deckAIExportResultMaxBytes))
			_ = rc.Close()
			if err != nil {
				return errors.New("读取打包结果失败")
			}
		}
	}
	if deckFiles != 1 {
		return fmt.Errorf("打包后应只有一个牌堆文件，实际 %d 个", deckFiles)
	}
	if len(resultData) == 0 {
		return errors.New("打包结果缺少牌堆文件")
	}
	return validateDeckAIResultData(resultRel, resultData)
}

func validateDeckAIResultData(name string, data []byte) error {
	formats := []string{"Dice!", "Seal", "SinaNya"}
	switch strings.ToLower(path.Ext(name)) {
	case ".yaml", ".yml":
		formats = []string{"SinaNya", "Seal"}
	case ".toml":
		formats = []string{"Seal"}
	}
	for _, format := range formats {
		info, err := tryDeckAIDeckInfo(data, format)
		if err != nil {
			continue
		}
		groups, items := deckAICountItems(info, format)
		if groups > 0 && items > 0 {
			return nil
		}
	}
	return errors.New("打包后的牌堆无法解析")
}
